package network

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/coder/websocket"
	"hreader/services/storage"
)

type pairing struct {
	ID, Name, Code, Token string
	Expires               int64
	Confirmed             bool
	decision              chan Peer
	Consent               bool
}

type connectionInfo struct {
	Address  string
	Local    bool
	Incoming bool
}

type link struct {
	info   connectionInfo
	token  string
	rpc    *Channel
	rank   int
	cancel context.CancelFunc
}

type Manager struct {
	sync.Mutex
	ctx             context.Context
	cancel          context.CancelFunc
	path, id        string
	cfg             settings
	cert            tls.Certificate
	server          *http.Server
	port            int
	pending         *pairing
	online          map[string]*link
	publicStatus    map[string]string
	nearby          map[string]string
	seen            map[string]time.Time
	busy            map[string]bool
	probes          map[string]time.Time
	notice, warning string
	serial          uint64
	last            map[string]time.Time
	refresh         chan struct{}
	wake            chan struct{}
	slots           chan struct{}
	public          atomic.Bool
	pairTimeout     time.Duration
	handler         Handler
	revoke          func(local, peer string) error
	previewMax      int
	paired          *pairPrompt
	connected       func(context.Context, *Channel)
}

func Start(path string, handler Handler, revoke func(local, peer string) error, connected ...func(context.Context, *Channel)) (*Manager, error) {
	return startWithRevocation(path, true, 60*time.Second, handler, revoke, connected...)
}

func start(path string, discover bool, timeout time.Duration, handlers ...Handler) (*Manager, error) {
	var handler Handler
	if len(handlers) > 0 {
		handler = handlers[0]
	}
	return startWithRevocation(path, discover, timeout, handler, nil)
}

func startWithRevocation(path string, discover bool, timeout time.Duration, handler Handler, revoke func(local, peer string) error, connected ...func(context.Context, *Channel)) (*Manager, error) {
	s, cert, err := load(path)
	if err != nil {
		return nil, err
	}
	leaf, _ := x509.ParseCertificate(cert.Certificate[0])
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{
		ctx: ctx, cancel: cancel, path: path, cfg: s, cert: cert, id: fingerprint(leaf),
		online: map[string]*link{}, publicStatus: map[string]string{}, seen: map[string]time.Time{}, nearby: map[string]string{},
		busy: map[string]bool{}, probes: map[string]time.Time{}, last: map[string]time.Time{}, pairTimeout: timeout,
		wake: make(chan struct{}, 1), refresh: make(chan struct{}, 1), slots: make(chan struct{}, 16),
	}
	if len(connected) > 0 {
		m.connected = connected[0]
	}
	m.handler = handler
	m.revoke = revoke
	m.previewMax = previewProtocolMax
	m.public.Store(s.Public)
	m.Lock()
	if err = m.listen(s.Port); err != nil {
		m.notify(err.Error())
	} else if s.Port == 0 {
		m.cfg.Port = m.port
		if err = storage.WriteJSON(path, m.cfg); err != nil {
			m.server.Close()
			m.Unlock()
			cancel()
			return nil, err
		}
	}
	m.Unlock()
	if discover {
		go m.discover()
	}
	go m.reconnect()
	go m.verifyNearby()
	return m, nil
}

func (m *Manager) Close() {
	m.cancel()
	m.Lock()
	defer m.Unlock()
	if m.server != nil {
		m.server.Close()
	}
	for _, l := range m.online {
		l.cancel()
	}
}

func (m *Manager) notify(msg string) { m.notice = msg; m.serial++ }

func (m *Manager) Status() string {
	m.Lock()
	defer m.Unlock()
	online := map[string]bool{}
	libraries := map[string]bool{}
	capable := map[string]bool{}
	connections := map[string]connectionInfo{}
	permissions := map[string]syncGrant{}
	for id, link := range m.online {
		connections[id] = link.info
		if link.rpc != nil {
			grant := link.rpc.remoteGrant
			grant.Generation = ""
			permissions[id] = grant
		}
		capable[id] = link.rpc.SyncAllowed()
		libraries[id] = link.rpc.SupportsLibraries()
		online[id] = true
	}
	b, _ := json.Marshal(map[string]any{
		"name": m.cfg.Name, "port": m.port, "public": m.cfg.Public,
		"peers": m.cfg.Peers, "online": online, "nearby": m.nearby, "pending": m.pending,
		"connections": connections, "publicStatus": m.publicStatus,
		"permissions": permissions, "libraries": libraries, "preview": capable, "paired": m.paired,
		"periodicSyncChecks": !m.cfg.SkipSyncChecks,
		"notice":             m.notice, "serial": m.serial, "warning": m.warning,
	})
	return string(b)
}

func (m *Manager) PeriodicSyncChecks() bool {
	m.Lock()
	defer m.Unlock()
	return !m.cfg.SkipSyncChecks
}

func (m *Manager) SetPeriodicSyncChecks(enabled bool) error {
	m.Lock()
	defer m.Unlock()
	config := m.cfg
	config.SkipSyncChecks = !enabled
	if err := storage.WriteJSON(m.path, config); err != nil {
		return err
	}
	m.cfg = config
	return nil
}

func validName(s string) bool {
	return len(s) > 0 && len(s) <= 60 && !strings.ContainsAny(s, ".\\") && !strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) })
}

func (m *Manager) Configure(name string, port int, public bool) error {
	m.Lock()
	defer m.Unlock()
	name = strings.TrimSpace(name)
	if !validName(name) || port < 1 || port > 65535 {
		return errors.New("请检查设备名（不含点或反斜杠，最多 60 字节）和端口")
	}
	prev := m.cfg
	if m.port != port {
		if err := m.listen(port); err != nil {
			return err
		}
	}
	m.cfg.Name, m.cfg.Port, m.cfg.Public = name, port, public
	if err := storage.WriteJSON(m.path, m.cfg); err != nil {
		m.cfg = prev
		if prev.Port != port {
			_ = m.listen(prev.Port)
		}
		return err
	}
	m.public.Store(public)
	if prev.Public && !public || prev.Port != port || prev.Name != name {
		for _, l := range m.online {
			l.cancel()
		}
		m.reject()
	}
	m.Refresh()
	return nil
}

func (m *Manager) Refresh() {
	select {
	case m.refresh <- struct{}{}:
	default:
	}
}

func address(host string, port int) (string, error) {
	host = strings.TrimSpace(host)
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	if host == "" || port < 1 || port > 65535 || strings.ContainsAny(host, " /?#@%\\") || strings.Contains(host, ":") && net.ParseIP(host) == nil {
		return "", errors.New("地址或端口无效")
	}
	return net.JoinHostPort(host, strconv.Itoa(port)), nil
}

func (m *Manager) savePeer(id string, p Peer) error {
	next := m.cfg
	next.Peers = maps.Clone(next.Peers)
	if p.Name == "" {
		if err := m.revokeSync(id); err != nil {
			return err
		}
		delete(next.Peers, id)
	} else {
		next.Peers[id] = p
	}
	if err := storage.WriteJSON(m.path, next); err != nil {
		return err
	}
	if p.Public != m.cfg.Peers[id].Public || p.Name == "" {
		delete(m.publicStatus, id)
	}
	old := m.cfg.Peers[id]
	m.cfg = next
	if p.Name == "" || p.Generation != old.Generation || p.Confirmed != old.Confirmed || p.Libraries != old.Libraries || p.AllowSync != old.AllowSync || p.AutoSync != old.AutoSync {
		m.disconnect(id)
	}
	return nil
}

func (m *Manager) disconnect(id string) {
	if m.paired != nil && m.paired.ID == id {
		m.paired = nil
	}
	if l := m.online[id]; l != nil {
		l.cancel()
		delete(m.online, id)
	}
}

func (m *Manager) revokeSync(id string) error {
	if m.revoke == nil {
		return nil
	}
	return m.revoke(m.id, id)
}

// WithPairedPeer orders offline settings changes against revocation.
func (m *Manager) WithPairedPeer(id string, fn func(local, generation string) error) error {
	m.Lock()
	defer m.Unlock()
	p, ok := m.cfg.Peers[id]
	if !ok {
		return errors.New("设备未配对")
	}
	return fn(m.id, p.Generation)
}

func (m *Manager) Update(id, host string, port int, remove bool) error {
	m.Lock()
	defer m.Unlock()
	p, ok := m.cfg.Peers[id]
	if !ok {
		return errors.New("设备未配对")
	}
	if remove {
		p = Peer{}
	} else if host == "" {
		p.Public = ""
	} else {
		a, err := address(host, port)
		if err != nil {
			return err
		}
		if m.owner(a, id) != "" {
			return errors.New("地址已绑定其他设备")
		}
		p.Public = a
	}
	if err := m.savePeer(id, p); err != nil {
		return err
	}
	m.disconnect(id)
	if m.pending != nil && m.pending.ID == id {
		m.reject()
	}
	select {
	case m.wake <- struct{}{}:
	default:
	}
	return nil
}

func (m *Manager) owner(a, except string) string {
	if a == "" {
		return ""
	}
	for id, p := range m.cfg.Peers {
		if id != except && (strings.EqualFold(p.Address, a) || strings.EqualFold(p.Public, a)) {
			return id
		}
	}
	return ""
}

func (m *Manager) listen(port int) error {
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: http.HandlerFunc(m.accept), ReadHeaderTimeout: 5 * time.Second, MaxHeaderBytes: 8192, TLSConfig: &tls.Config{Certificates: []tls.Certificate{m.cert}, MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAnyClientCert, NextProtos: []string{"http/1.1"}}}
	if m.server != nil {
		m.server.Close()
	}
	m.server = srv
	m.port = ln.Addr().(*net.TCPAddr).Port
	go srv.Serve(tls.NewListener(&filteredListener{ln, &m.public}, srv.TLSConfig))
	return nil
}

func local(ip net.IP) bool { return ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() }

const route = "/sync/v1/connect"

func (m *Manager) accept(w http.ResponseWriter, r *http.Request) {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	m.Lock()
	allowed := m.cfg.Public || local(net.ParseIP(host))
	m.Unlock()
	if !allowed || r.URL.Path != route || r.Header.Get("Origin") != "" {
		http.NotFound(w, r)
		return
	}
	select {
	case m.slots <- struct{}{}:
	default:
		http.Error(w, "busy", 503)
		return
	}
	defer func() { <-m.slots }()
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	m.session(c, r.TLS, false, r.URL.Query().Get("pair") == "1", false, "", r.RemoteAddr)
}

// Drop non-local connections before TLS unless the user enabled public access.
type filteredListener struct {
	net.Listener
	public *atomic.Bool
}

func (l *filteredListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if l.public.Load() || local(c.RemoteAddr().(*net.TCPAddr).IP) {
			return c, nil
		}
		c.Close()
	}
}

// SetAccess replaces the complete grant. A link is bound to the choices
// exchanged at its handshake, so even an in-flight preview must reconnect.
func (m *Manager) SetAccess(id string, libraries []string, allow, auto bool, closeDefault func(local, generation string) error) error {
	m.Lock()
	defer m.Unlock()
	old, ok := m.cfg.Peers[id]
	if !ok || (m.pending != nil && m.pending.ID == id) {
		return errors.New("设备未配对或正在配对")
	}
	p, err := access(libraries, allow, auto)
	if err != nil {
		return err
	}
	p.Name, p.Address, p.Public, p.Generation = old.Name, old.Address, old.Public, old.Generation
	if old == p {
		return nil
	}
	if p.Generation != "" && (!old.Confirmed || old.AutoSync && !p.AutoSync) && closeDefault != nil {
		if err := closeDefault(m.id, p.Generation); err != nil {
			return err
		}
	}
	if err := m.savePeer(id, p); err != nil {
		return err
	}
	select {
	case m.wake <- struct{}{}:
	default:
	}
	return nil
}

func access(libraries []string, allow, auto bool) (Peer, error) {
	for _, id := range libraries {
		if id == "" || strings.ContainsAny(id, ",:/") {
			return Peer{}, errors.New("无效的书库")
		}
	}
	return Peer{Confirmed: true, Libraries: strings.Join(libraries, ","), AllowSync: allow, AutoSync: allow && auto}, nil
}

func (c *Channel) SupportsLibraries() bool { return c != nil && c.library && c.ctx.Err() == nil }
func (c *Channel) Shares(id string) bool {
	if id == "" || !c.SupportsLibraries() || c.shares == nil {
		return false
	}
	return c.shares(id)
}

// Old identity files only stored Shared. Ignoring that field defaults all
// existing peers to sharing, while subsequent opt-outs survive restarts.
func (p Peer) sharesLibrary(id string) bool {
	if p.Confirmed {
		return id != "" && slices.Contains(strings.Split(p.Libraries, ","), id)
	}
	for _, x := range strings.Split(p.Excluded, ",") {
		if x == id {
			return false
		}
	}
	return true
}

func (c *Channel) ChatMode(id string) string {
	if !c.Shares(id) || c.chatMode == nil {
		return ""
	}
	return c.chatMode(id)
}

// LibraryPeers returns a copy so discovery never holds the manager lock during RPC.
func (m *Manager) LibraryPeers() map[string]string {
	m.Lock()
	defer m.Unlock()
	peers := map[string]string{}
	for id, link := range m.online {
		if link.rpc.SupportsLibraries() {
			peers[id] = m.cfg.Peers[id].Name
		}
	}
	return peers
}
