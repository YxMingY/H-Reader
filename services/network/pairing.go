package network

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type syncGrant struct {
	Confirmed           bool
	Generation          string
	AllowSync, AutoSync bool
}

type hello struct {
	Consent    int `json:",omitempty"`
	Library    int `json:",omitempty"`
	Name       string
	Port       int
	Trusted    bool
	PublicDial bool
	Existing   string `json:",omitempty"`
	PreviewMax int    `json:",omitempty"`
	Preview    int    `json:",omitempty"`
	WriteMax   int    `json:",omitempty"`
}

func (m *Manager) reject() {
	if p := m.pending; p != nil {
		select {
		case p.decision <- Peer{}:
		default:
		}
		m.pending = nil
	}
}

func (m *Manager) Decide(token string, yes bool, libraries []string, allow, auto bool) error {
	m.Lock()
	defer m.Unlock()
	p := m.pending
	if p == nil || token != p.Token || time.Now().UnixMilli() >= p.Expires {
		return errors.New("配对已结束")
	}
	if !yes {
		m.reject()
	} else if !p.Confirmed {
		grant, err := access(libraries, allow, auto)
		if err != nil {
			return err
		}
		p.Confirmed = true
		p.decision <- grant
	}
	return nil
}

func (m *Manager) session(c *websocket.Conn, state *tls.ConnectionState, out, pair, manual bool, a, endpoint string) {
	host, _, _ := net.SplitHostPort(endpoint)
	defer c.CloseNow()
	c.SetReadLimit(2048)
	ctx, cancel := context.WithCancel(m.ctx)
	defer cancel()
	handshake, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	id := fingerprint(state.PeerCertificates[0])
	if id == m.id {
		return
	}
	m.Lock()
	saved, known := m.cfg.Peers[id]
	me := hello{Consent: 1, Name: m.cfg.Name, Port: m.port, Trusted: known, PublicDial: out && (manual || a == saved.Public)}
	if m.handler != nil {
		me.Preview, me.PreviewMax = 1, m.previewMax
		if m.previewMax >= 3 {
			me.Library = 1
			me.WriteMax = syncWriteProtocolMax
		}
		if existing := m.online[id]; existing != nil {
			me.Existing = existing.token
		}
	}
	m.Unlock()
	var other hello
	if wsjson.Write(handshake, c, me) != nil || wsjson.Read(handshake, c, &other) != nil || !validName(other.Name) || other.Port < 1 || other.Port > 65535 {
		return
	}
	if !out {
		a = net.JoinHostPort(host, strconv.Itoa(other.Port))
	}
	newPair := !known || !other.Trusted
	if newPair {
		if !pair {
			if known {
				m.Lock()
				if current, stillKnown := m.cfg.Peers[id]; stillKnown && current == saved && m.pending == nil {
					if err := m.savePeer(id, Peer{}); err != nil {
						m.notify(err.Error())
					} else {
						m.notify(other.Name + " 已解除配对，请重新配对")
					}
				}
				m.Unlock()
			}
			return
		}
		pairAddress := a
		if !out && other.PublicDial {
			pairAddress = ""
		}
		var generation string
		if negotiatedWrite(me, other) > 0 || other.Consent == 1 {
			tag, err := state.ExportKeyingMaterial("hreader pairing generation v1", nil, 32)
			if err != nil {
				return
			}
			generation = fmt.Sprintf("%x", tag)
		}
		if !m.confirm(ctx, c, state, id, other.Name, pairAddress, generation, other.Consent == 1) {
			return
		}
	}
	m.Lock()
	p, ok := m.cfg.Peers[id]
	m.Unlock()
	if !ok || !newPair && p != saved {
		return
	}
	var remote syncGrant
	modern := other.Consent == 1
	if modern {
		// Exchange only after both decisions have been saved. A reconnect
		// must prove the same pairing generation and current consent again.
		local := syncGrant{Confirmed: p.Confirmed, Generation: p.Generation, AllowSync: p.Confirmed && p.AllowSync, AutoSync: p.Confirmed && p.AutoSync}
		exchange, done := context.WithTimeout(ctx, 5*time.Second)
		defer done()
		if wsjson.Write(exchange, c, local) != nil || wsjson.Read(exchange, c, &remote) != nil {
			return
		}
	}
	m.Lock()
	if current, exists := m.cfg.Peers[id]; !exists || current != p {
		m.Unlock()
		return
	}
	if m.ctx.Err() != nil || !pair && out && p.Public != saved.Public {
		m.Unlock()
		return
	}
	// Learn addresses and display names only from an authenticated peer.
	if manual && out {
		if m.owner(a, id) != "" {
			m.Unlock()
			return
		}
		if p.Public != a {
			p.Public = a
			if err := m.savePeer(id, p); err != nil {
				m.notify(err.Error())
				m.Unlock()
				return
			}
		}
	}
	if !out && other.PublicDial && p.Address == a {
		p.Address = ""
		if err := m.savePeer(id, p); err != nil {
			m.notify(err.Error())
			m.Unlock()
			return
		}
	}
	learnAddress := !out && !other.PublicDial && local(net.ParseIP(host)) && m.owner(a, id) == ""
	if p.Name != other.Name || (learnAddress && p.Address != a) {
		p.Name = other.Name
		if learnAddress {
			p.Address = a
		}
		if err := m.savePeer(id, p); err != nil {
			m.notify(err.Error())
			m.Unlock()
			return
		}
	}
	if out && a == p.Public {
		m.publicStatus[id] = "上次连接成功"
	}
	// Both ends rank the same physical socket first.
	rank := 0
	if out == (m.id < id) {
		rank++
	}
	if me.PublicDial || (!out && other.PublicDial) {
		rank += 2
	}
	// Both peers must agree to keep the same authenticated connection.
	// Simultaneous initial dials still converge via the rank above.
	if me.Existing != "" && me.Existing == other.Existing {
		m.Unlock()
		return
	}
	l := &link{rank: rank, cancel: cancel, info: connectionInfo{
		Address: endpoint, Local: local(net.ParseIP(host)), Incoming: !out,
	}}
	if me.Preview > 0 && other.Preview > 0 {
		secret, err := state.ExportKeyingMaterial("hreader preview v1", nil, 32)
		if err != nil {
			m.Unlock()
			return
		}
		token, err := state.ExportKeyingMaterial("hreader link id v1", nil, 16)
		if err != nil {
			m.Unlock()
			return
		}
		l.token = fmt.Sprintf("%x", token)
		version := negotiatedPreview(me, other)
		l.rpc = newChannel(ctx, c, secret, m.id < id, version)
		l.rpc.localID, l.rpc.peerID = m.id, id
		l.rpc.remoteGrant = remote
		l.rpc.syncEnabled = modern && p.Confirmed && p.AllowSync && remote.Confirmed && remote.AllowSync && p.Generation != "" && p.Generation == remote.Generation
		l.rpc.autoEnabled = l.rpc.syncEnabled && p.AutoSync && remote.AutoSync
		if l.rpc.syncEnabled {
			l.rpc.writeVersion = negotiatedWrite(me, other)
		}
		l.rpc.generation = p.Generation
		l.rpc.library = (modern || !p.Confirmed) && version >= 3 && me.Library == 1 && other.Library == 1
		l.rpc.chatMode = func(library string) string {
			m.Lock()
			defer m.Unlock()
			peer, ok := m.cfg.Peers[id]
			if ok && m.online[id] == l && peer.Generation == p.Generation && ctx.Err() == nil && peer.sharesLibrary(library) {
				if peer.Confirmed {
					return "write"
				}
				for _, grant := range strings.Split(peer.Chats, ",") {
					key, mode, _ := strings.Cut(grant, ":")
					if key == library {
						return mode
					}
				}
			}
			return ""
		}
		l.rpc.shares = func(library string) bool {
			m.Lock()
			defer m.Unlock()
			peer, paired := m.cfg.Peers[id]
			if !paired || m.online[id] != l || ctx.Err() != nil || peer.Generation != p.Generation {
				return false
			}
			return peer.sharesLibrary(library)
		}
		l.rpc.writeAuthorized = func(apply func() error) error {
			m.Lock()
			defer m.Unlock()
			peer, paired := m.cfg.Peers[id]
			if !l.rpc.syncEnabled || !paired || peer.Generation != p.Generation || m.online[id] != l || ctx.Err() != nil {
				return ErrSyncWriteUnavailable
			}
			return apply()
		}
	}
	if old := m.online[id]; old != nil {
		if old.rank >= l.rank {
			m.Unlock()
			return
		}
		log.Printf("network peer=%.8s replacing simultaneous connection rank=%d new=%d", id, old.rank, l.rank)
		old.cancel()
	}
	m.online[id] = l
	log.Printf("network peer=%.8s connected local=%t incoming=%t", id, l.info.Local, !out)
	if m.paired != nil && m.paired.ID == id && !l.rpc.SyncAllowed() {
		m.paired = nil
	}
	if l.rpc.SyncAllowed() && newPair && out {
		m.paired = &pairPrompt{ID: id, Name: p.Name, Token: fmt.Sprintf("%x", randBytes(16))}
	}
	if time.Since(m.last[id]) > 8*time.Second {
		m.notify("已连接到" + p.Name)
		m.last[id] = time.Now()
	}
	m.Unlock()
	defer func() {
		m.Lock()
		if m.online[id] == l {
			m.disconnect(id)
		}
		m.Unlock()
	}()
	closed := ctx
	if l.rpc == nil {
		closed = c.CloseRead(ctx)
	} else {
		go func() {
			defer cancel()
			if err := l.rpc.serve(m.handler); err != nil && ctx.Err() == nil {
				log.Printf("network peer=%.8s read loop ended cause=%T close_status=%d", id, err, websocket.CloseStatus(err))
			}
		}()
	}
	if l.rpc.AutoAllowed() && m.connected != nil {
		go m.connected(ctx, l.rpc)
	}
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-closed.Done():
			return
		case <-tick.C:
			// Pong handling shares the stream with preview chunks. Allow a slow
			// frame to complete before declaring the peer offline.
			ping, done := context.WithTimeout(ctx, 10*time.Second)
			err := c.Ping(ping)
			timedOut := errors.Is(ping.Err(), context.DeadlineExceeded)
			done()
			if err != nil {
				if ctx.Err() == nil {
					log.Printf("network peer=%.8s heartbeat failed timeout=%t cause=%T", id, timedOut, err)
				}
				return
			}
		}
	}
}

func (m *Manager) confirm(parent context.Context, c *websocket.Conn, state *tls.ConnectionState, id, name, a, generation string, consent bool) bool {
	// TLS 1.3 exporter binds the code to the handshake and both authenticated keys.
	ids := []string{m.id, id}
	slices.Sort(ids)
	raw, err := state.ExportKeyingMaterial("hreader pairing v1", []byte(ids[0]+ids[1]), 8)
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(parent, m.pairTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	p := &pairing{ID: id, Name: name, Code: fmt.Sprintf("%06d", binary.BigEndian.Uint64(raw)%1000000), Token: fmt.Sprintf("%x", randBytes(16)), Expires: deadline.UnixMilli(), Consent: consent, decision: make(chan Peer, 1)}
	m.Lock()
	if m.pending != nil || m.owner(a, id) != "" {
		m.Unlock()
		return false
	}
	m.pending = p
	m.Unlock()
	defer func() {
		m.Lock()
		if m.pending == p {
			m.pending = nil
			m.notify("配对已取消或超时")
		}
		m.Unlock()
	}()
	// Keep reading after the peer's confirmation so a disconnect immediately
	// dismisses the dialog, even while the local user is still deciding.
	remote := make(chan bool, 2)
	go func() {
		var yes bool
		if wsjson.Read(ctx, c, &yes) != nil || !yes {
			remote <- false
			return
		}
		remote <- true
		var ready string
		remote <- (wsjson.Read(ctx, c, &ready) == nil && ready == "ready")
	}()
	var peer Peer
	localOK, remoteOK, ready, sent := false, false, false, false
	for !localOK || !remoteOK || !ready {
		select {
		case <-ctx.Done():
			return false
		case peer = <-p.decision:
			if !peer.Confirmed || wsjson.Write(ctx, c, true) != nil {
				return false
			}
			localOK = true
		case yes := <-remote:
			if !yes {
				return false
			}
			if remoteOK {
				ready = true
			} else {
				remoteOK = true
			}
		}
		if localOK && remoteOK && !sent {
			sent = true
			if wsjson.Write(ctx, c, "ready") != nil {
				return false
			}
		}
	}
	m.Lock()
	defer m.Unlock()
	if m.pending != p || ctx.Err() != nil || m.owner(a, id) != "" {
		return false
	}
	if err = m.revokeSync(id); err != nil {
		m.pending = nil
		m.notify(err.Error())
		return false
	}
	peer.Public = m.cfg.Peers[id].Public
	peer.Name = name
	peer.Address = a
	peer.Generation = generation
	if err = m.savePeer(id, peer); err != nil {
		m.pending = nil
		m.notify(err.Error())
		return false
	}
	m.pending = nil
	return true
}

var mismatch = errors.New("地址对应的设备身份已变化，已拒绝连接")

const previewProtocolMax = 3
const ModelPreferencesWriteVersion = 3
const syncWriteProtocolMax = ModelPreferencesWriteVersion

func negotiatedWrite(a, b hello) int {
	if negotiatedPreview(a, b) < 3 {
		return 0
	}
	return max(0, min(a.WriteMax, b.WriteMax, syncWriteProtocolMax))
}

// Older peers only enable RPC for Preview == 1. Advertise extensions separately.
func negotiatedPreview(a, b hello) int {
	if a.Preview == 0 || b.Preview == 0 {
		return 0
	}
	return max(1, min(a.PreviewMax, b.PreviewMax, previewProtocolMax))
}
