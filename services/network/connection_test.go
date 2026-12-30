package network

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"hreader/services/storage"
)

func instance(t *testing.T, path string, handlers ...Handler) *Manager {
	t.Helper()
	if path == "" {
		path = filepath.Join(t.TempDir(), "identity.json")
	}
	if _, err := os.Stat(path); os.IsNotExist(err) {
		cfg, _, err := load(path)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Port = 0
		if err := storage.WriteJSON(path, cfg); err != nil {
			t.Fatal(err)
		}
	}
	m, err := start(path, false, 60*time.Second, handlers...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	if m.port == 0 {
		t.Fatal(m.Status())
	}
	return m
}

func await(t *testing.T, m *Manager, f func() bool) {
	t.Helper()
	until := time.Now().Add(7 * time.Second)
	for time.Now().Before(until) {
		m.Lock()
		ok := f()
		m.Unlock()
		if ok {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal(m.Status())
}

func pending(t *testing.T, m *Manager) pairing {
	t.Helper()
	await(t, m, func() bool { return m.pending != nil })
	m.Lock()
	defer m.Unlock()
	return *m.pending
}

func TestPairReconnectRevoke(t *testing.T) {
	a, b := instance(t, ""), instance(t, "")
	if err := a.Connect("127.0.0.1", b.port); err != nil {
		t.Fatal(err)
	}
	x, y := pending(t, a), pending(t, b)
	if x.Code != y.Code || len(x.Code) != 6 {
		t.Fatal("code mismatch")
	}
	a.Decide(x.Token, true, []string{"qa", "new"}, true, true)
	b.Decide(y.Token, false, []string{"qa", "new"}, true, true)
	await(t, a, func() bool { return a.pending == nil && len(a.cfg.Peers) == 0 })
	if err := a.Connect("127.0.0.1", b.port); err != nil {
		t.Fatal(err)
	}
	x, y = pending(t, a), pending(t, b)
	if a.Decide("stale", true, nil, true, true) == nil {
		t.Fatal("accepted stale decision")
	}
	a.Decide(x.Token, true, []string{"qa", "new"}, true, true)
	b.Decide(y.Token, true, []string{"qa", "new"}, true, true)
	await(t, a, func() bool { return a.online[b.id] != nil })
	await(t, b, func() bool { return b.online[a.id] != nil })
	// Cross-dials must converge on the same direction on both sides.
	results := make(chan error, 2)
	go func() { results <- a.dial(fmt.Sprintf("127.0.0.1:%d", b.port), b.id, false) }()
	go func() { results <- b.dial(fmt.Sprintf("127.0.0.1:%d", a.port), a.id, false) }()
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	await(t, a, func() bool { return len(a.online) == 1 && a.online[b.id].rank == 1 })
	await(t, b, func() bool { return len(b.online) == 1 && b.online[a.id].rank == 1 })
	b.Close()
	await(t, a, func() bool { return len(a.online) == 0 })
	c := instance(t, b.path)
	if c.id != b.id {
		t.Fatal("identity changed")
	}
	await(t, c, func() bool { return c.online[a.id] != nil })
	d := instance(t, "")
	if err := a.dial(fmt.Sprintf("127.0.0.1:%d", d.port), b.id, false); !errors.Is(err, mismatch) {
		t.Fatal(err)
	}
	if err := a.Update(c.id, "", 0, true); err != nil {
		t.Fatal(err)
	}
	await(t, c, func() bool { return len(c.online) == 0 })
	if err := c.dial(fmt.Sprintf("127.0.0.1:%d", a.port), a.id, false); err != nil {
		t.Fatal(err)
	}
	await(t, c, func() bool { return len(c.cfg.Peers) == 0 })
	await(t, a, func() bool { return a.pending == nil && len(a.online) == 0 && len(a.cfg.Peers) == 0 })
}

func TestMulticast(t *testing.T) {
	if os.Getenv("HREADER_MDNS_TEST") == "" {
		t.Skip("requires multicast on a private network")
	}
	a, b := instance(t, ""), instance(t, "")
	go a.discover()
	go b.discover()
	await(t, a, func() bool { return slices.Contains(slices.Collect(maps.Values(a.nearby)), b.cfg.Name) })
	await(t, b, func() bool { return slices.Contains(slices.Collect(maps.Values(b.nearby)), a.cfg.Name) })
}

func TestTimeout(t *testing.T) {
	a := instance(t, "")
	a.pairTimeout = 500 * time.Millisecond
	var err error
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b := instance(t, "")
	if err = a.Connect("localhost", b.port); err != nil {
		t.Fatal(err)
	}
	p := pending(t, b)
	if err = b.Decide(p.Token, true, []string{"qa", "new"}, true, true); err != nil {
		t.Fatal(err)
	}
	await(t, b, func() bool { return b.pending == nil && len(b.cfg.Peers) == 0 })
	await(t, a, func() bool { return a.pending == nil && len(a.cfg.Peers) == 0 })
}

func TestPublicFirstThenFallback(t *testing.T) {
	// Hold the TLS handshake at a synthetic public endpoint. LAN must wait.
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	path := filepath.Join(t.TempDir(), "local.json")
	cfg, cert, err := load(path)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(cert.Certificate[0])
	b := instance(t, "")
	b.Lock()
	err = b.savePeer(fingerprint(leaf), Peer{Name: cfg.Name, Address: "127.0.0.1:1"})
	b.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Port = 0
	cfg.Peers[b.id] = Peer{Name: b.cfg.Name, Address: fmt.Sprintf("[::1]:%d", b.port), Public: ln.Addr().String()}
	if err = storage.WriteJSON(path, cfg); err != nil {
		t.Fatal(err)
	}
	ln.SetDeadline(time.Now().Add(2 * time.Second))
	a := instance(t, path)
	first, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	a.Lock()
	online := len(a.online)
	a.Unlock()
	first.Close()
	if online != 0 {
		t.Fatal("LAN connected before public attempt finished")
	}
	await(t, a, func() bool { return a.online[b.id] != nil })
	await(t, b, func() bool { return b.online[a.id] != nil })
	var status struct {
		Connections  map[string]connectionInfo
		PublicStatus map[string]string
		Peers        map[string]Peer
	}
	if err := json.Unmarshal([]byte(a.Status()), &status); err != nil {
		t.Fatal(err)
	}
	info := status.Connections[b.id]
	if !info.Local || info.Incoming || info.Address != cfg.Peers[b.id].Address ||
		status.Peers[b.id].Public != ln.Addr().String() || status.PublicStatus[b.id] != "上次连接失败" {
		t.Fatalf("wrong fallback route: %+v", status)
	}
	// Wait through a full reconnect cycle while the LAN socket is healthy.
	ln.SetDeadline(time.Now().Add(3500 * time.Millisecond))
	if extra, err := ln.Accept(); err == nil {
		extra.Close()
		t.Fatal("retried public endpoint while LAN was healthy")
	} else if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal(err)
	}

}

func TestAddress(t *testing.T) {
	for _, s := range []string{"::1", "[::1]", "localhost", "192.168.1.2"} {
		if _, err := address(s, 1234); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range []string{"", "http://host", "abc:12", "host/path", "a@host"} {
		if _, err := address(s, 1234); err == nil {
			t.Fatalf("accepted %q", s)
		}
	}
}

func TestManualAddressSavedAndReconnects(t *testing.T) {
	a, b := instance(t, ""), instance(t, "")
	if err := a.Connect("127.0.0.1", b.port); err != nil {
		t.Fatal(err)
	}
	x, y := pending(t, a), pending(t, b)
	if err := a.Decide(x.Token, true, []string{"qa", "new"}, true, true); err != nil {
		t.Fatal(err)
	}
	if err := b.Decide(y.Token, true, []string{"qa", "new"}, true, true); err != nil {
		t.Fatal(err)
	}
	await(t, a, func() bool { return a.online[b.id] != nil })
	if err := a.ConnectManual("localhost", b.port); err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("localhost:%d", b.port)
	await(t, a, func() bool {
		return a.cfg.Peers[b.id].Public == want && a.online[b.id] != nil && a.online[b.id].rank >= 2
	})
	path := a.path
	a.Close()
	await(t, b, func() bool { return b.online[a.id] == nil })
	c := instance(t, path)
	await(t, c, func() bool {
		return c.online[b.id] != nil && c.online[b.id].rank >= 2 && c.notice == "已连接到"+b.cfg.Name
	})
}

func TestNewIdentityDefaultPort(t *testing.T) {
	cfg, _, err := load(filepath.Join(t.TempDir(), "identity.json"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Port != 19132 {
		t.Fatalf("default port = %d", cfg.Port)
	}
}

func TestRemotePairAndVerifiedNearby(t *testing.T) {
	a, b, other := instance(t, ""), instance(t, ""), instance(t, "")
	if err := a.ConnectManual("127.0.0.1", b.port); err != nil {
		t.Fatal(err)
	}
	x, y := pending(t, a), pending(t, b)
	if err := a.Decide(x.Token, true, []string{"qa", "new"}, true, true); err != nil {
		t.Fatal(err)
	}
	if err := b.Decide(y.Token, true, []string{"qa", "new"}, true, true); err != nil {
		t.Fatal(err)
	}
	await(t, b, func() bool { return b.online[a.id] != nil })
	a.Lock()
	name := a.cfg.Name
	a.Unlock()
	b.Lock()
	if got := b.cfg.Peers[a.id].Address; got != "" {
		b.Unlock()
		t.Fatalf("remote source stored as peer address: %s", got)
	}
	wrong := fmt.Sprintf("127.0.0.1:%d", other.port)
	correct := fmt.Sprintf("127.0.0.1:%d", a.port)
	b.nearby[wrong] = name
	b.nearby[correct] = name
	b.Unlock()
	await(t, b, func() bool { return b.cfg.Peers[a.id].Address == correct })
	b.Lock()
	defer b.Unlock()
	if b.owner(wrong, "") != "" {
		t.Fatal("associated a same-name device with the wrong identity")
	}
}

func TestAuthenticatedPreviewChannel(t *testing.T) {
	cancelled := make(chan struct{}, 1)
	started := make(chan struct{}, 1)
	handler := func(ctx context.Context, _ []byte, method string, body json.RawMessage) (any, error) {
		if method == "wait" {
			started <- struct{}{}
			<-ctx.Done()
			cancelled <- struct{}{}
			return nil, ctx.Err()
		}
		return body, nil
	}
	a, b := instance(t, "", handler), instance(t, "", handler)
	if _, err := a.PreviewChannel(b.id); err == nil {
		t.Fatal("preview before pairing")
	}
	if err := a.ConnectManual("127.0.0.1", b.port); err != nil {
		t.Fatal(err)
	}
	x, y := pending(t, a), pending(t, b)
	if err := a.Decide(x.Token, true, []string{"qa", "new"}, true, true); err != nil {
		t.Fatal(err)
	}
	if err := b.Decide(y.Token, true, []string{"qa", "new"}, true, true); err != nil {
		t.Fatal(err)
	}
	await(t, a, func() bool { return a.online[b.id] != nil })
	await(t, b, func() bool { return b.online[a.id] != nil })
	left, err := a.PreviewChannel(b.id)
	if err != nil {
		t.Fatal(err)
	}
	right, err := b.PreviewChannel(a.id)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(left.KeyDigestSecret(), right.KeyDigestSecret()) {
		t.Fatal("connection secrets differ")
	}
	a.Lock()
	hasPrompt := a.paired != nil && a.paired.ID == b.id
	a.Unlock()
	b.Lock()
	remotePrompt := b.paired != nil
	b.Unlock()
	if !hasPrompt || remotePrompt {
		t.Fatal("preview prompt must only appear on initiator")
	}
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	results := make(chan error, 2)
	value := string(bytes.Repeat([]byte("a"), chunkSize*2))
	for _, ch := range []*Channel{left, right} {
		go func() {
			var reply string
			err := ch.Call(ctx, "echo", value, &reply)
			if err == nil && reply != value {
				err = errors.New("chunked reply mismatch")
			}
			results <- err
		}()
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	type claim struct {
		end func()
		err error
	}
	claims := make(chan claim, 2)
	for _, ch := range []*Channel{left, right} {
		go func() {
			end, err := ch.BeginComparison(ctx)
			claims <- claim{end, err}
		}()
	}
	first, second := <-claims, <-claims
	if (first.err == nil) == (second.err == nil) {
		t.Fatalf("expected one preview reservation, got %v and %v", first.err, second.err)
	}
	if first.end != nil {
		first.end()
	}
	if second.end != nil {
		second.end()
	}
	end, err := right.BeginComparison(ctx)
	if err != nil {
		t.Fatal(err)
	}
	end()
	request, cancel := context.WithCancel(ctx)
	go func() { var reply bool; results <- left.Call(request, "wait", nil, &reply) }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	cancel()
	if err := <-results; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	select {
	case <-cancelled:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := a.Update(b.id, "", 0, true); err != nil {
		t.Fatal(err)
	}
	if _, err := a.PreviewChannel(b.id); err == nil {
		t.Fatal("preview after revocation")
	}
}

func TestPreviewTransferRoundByteAccounting(t *testing.T) {
	echo := func(_ context.Context, _ []byte, _ string, data json.RawMessage) (any, error) {
		return data, nil
	}
	a, b := instance(t, "", echo), instance(t, "", echo)
	if err := a.Connect("127.0.0.1", b.port); err != nil {
		t.Fatal(err)
	}
	x, y := pending(t, a), pending(t, b)
	if err := a.Decide(x.Token, true, []string{"qa", "new"}, true, true); err != nil {
		t.Fatal(err)
	}
	if err := b.Decide(y.Token, true, []string{"qa", "new"}, true, true); err != nil {
		t.Fatal(err)
	}
	await(t, a, func() bool { return a.online[b.id] != nil })
	await(t, b, func() bool { return b.online[a.id] != nil })
	left, err := a.PreviewChannel(b.id)
	if err != nil {
		t.Fatal(err)
	}
	right, err := b.PreviewChannel(a.id)
	if err != nil {
		t.Fatal(err)
	}
	endLeft := left.BeginTransferRound("qa-round")
	defer endLeft()
	endRight := right.BeginTransferRound("qa-round")
	defer endRight()
	value := string(bytes.Repeat([]byte("x"), 2<<20))
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var response string
	if err := left.Call(ctx, "echo", value, &response); err != nil {
		t.Fatal(err)
	}
	if response != value {
		t.Fatal("echo payload changed")
	}
	sent := left.RoundTransferStats("qa-round")
	received := right.RoundTransferStats("qa-round")
	if sent.SentBytes == 0 || sent.SentBytes != received.ReceivedBytes || sent.ReceivedBytes != received.SentBytes {
		t.Fatalf("peer transfer totals disagree: left=%+v right=%+v", sent, received)
	}
	endLeft()
	endRight()
}

// Hold one direction of the TLS stream long enough to miss the old two-second
// heartbeat deadline while an actual multi-frame preview request is in flight.
func TestPreviewSurvivesStalledStream(t *testing.T) {
	testPreviewStream(t, false)
}

func TestPreviewSustainedSlowStream(t *testing.T) {
	if os.Getenv("HREADER_SLOW_TEST") != "1" {
		t.Skip("set HREADER_SLOW_TEST=1 for 64 KiB/s proxy")
	}
	testPreviewStream(t, true)
}

func testPreviewStream(t *testing.T, slow bool) {
	echo := func(_ context.Context, _ []byte, _ string, data json.RawMessage) (any, error) {
		return data, nil
	}
	a, b := instance(t, "", echo), instance(t, "", echo)
	proxy, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	var pause atomic.Bool
	go func() {
		client, err := proxy.Accept()
		if err != nil {
			return
		}
		defer client.Close()
		server, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", b.port))
		if err != nil {
			return
		}
		defer server.Close()
		go io.Copy(client, server)
		buf := make([]byte, 32<<10)
		for {
			n, err := client.Read(buf)
			if err != nil {
				return
			}
			if pause.Swap(false) && !slow {
				time.Sleep(4500 * time.Millisecond)
			}
			if slow {
				time.Sleep(time.Second * time.Duration(n) / (64 << 10))
			}
			if _, err := server.Write(buf[:n]); err != nil {
				return
			}
		}
	}()
	if err := a.Connect("127.0.0.1", proxy.Addr().(*net.TCPAddr).Port); err != nil {
		t.Fatal(err)
	}
	x, y := pending(t, a), pending(t, b)
	if err := a.Decide(x.Token, true, []string{"qa", "new"}, true, true); err != nil {
		t.Fatal(err)
	}
	if err := b.Decide(y.Token, true, []string{"qa", "new"}, true, true); err != nil {
		t.Fatal(err)
	}
	await(t, a, func() bool { return a.online[b.id] != nil })
	await(t, b, func() bool { return b.online[a.id] != nil })
	ch, err := a.PreviewChannel(b.id)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	release, err := ch.BeginComparison(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pause.Store(true)
	data := bytes.Repeat([]byte("x"), 2<<20)
	var reply []byte
	if err := ch.Call(ctx, "compare", data, &reply); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(reply, data) || pause.Load() {
		t.Fatal("stalled transfer did not complete")
	}
	// A later connection with a higher rank must leave this preview intact.
	if err := a.ConnectManual("localhost", b.port); err != nil {
		t.Fatal(err)
	}
	await(t, a, func() bool { return a.cfg.Peers[b.id].Public != "" })
	release()
	for i := range 12 {
		finish, err := ch.BeginComparison(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var answer int
		err = ch.Call(ctx, "summary", i, &answer)
		finish()
		if err != nil || answer != i {
			t.Fatalf("request %d: got %d, err %v", i, answer, err)
		}
	}
}

func TestPreviewNegotiation(t *testing.T) {
	modern := hello{Preview: 1, PreviewMax: previewProtocolMax}
	for _, tc := range []struct {
		peer hello
		want int
	}{{hello{}, 0}, {hello{Preview: 1}, 1}, {hello{Preview: 1, PreviewMax: 2}, 2}, {modern, 3}} {
		if negotiatedPreview(modern, tc.peer) != tc.want || negotiatedPreview(tc.peer, modern) != tc.want {
			t.Fatalf("unexpected negotiation with %+v", tc.peer)
		}
	}
}
func TestDefaultSyncWriteNegotiation(t *testing.T) {
	current := hello{Preview: 1, PreviewMax: 3, WriteMax: syncWriteProtocolMax}
	for _, version := range []int{0, 1, 2, 3} {
		peer := hello{Preview: 1, PreviewMax: 3, WriteMax: version}
		if negotiatedWrite(current, peer) != version || negotiatedWrite(peer, current) != version {
			t.Fatalf("negotiation with write version %d changed compatibility", version)
		}
	}
}

func TestNearbyRetriesTransientDialWithoutSavingPublic(t *testing.T) {
	if retryableDial(mismatch) || retryableDial(context.Canceled) || !retryableDial(fmt.Errorf("handshake: %w", context.DeadlineExceeded)) {
		t.Fatal("unexpected retry policy")
	}
	a, b := instance(t, ""), instance(t, "")
	proxy, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	go func() {
		first, err := proxy.Accept()
		if err != nil {
			return
		}
		first.Close()
		second, err := proxy.Accept()
		if err != nil {
			return
		}
		defer second.Close()
		server, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", b.port))
		if err != nil {
			return
		}
		defer server.Close()
		go io.Copy(second, server)
		io.Copy(server, second)
	}()
	if err := a.Connect("127.0.0.1", proxy.Addr().(*net.TCPAddr).Port); err != nil {
		t.Fatal(err)
	}
	x, y := pending(t, a), pending(t, b)
	if x.Code != y.Code || a.Decide(x.Token, true, []string{"qa", "new"}, true, true) != nil || b.Decide(y.Token, true, []string{"qa", "new"}, true, true) != nil {
		t.Fatal("pairing failed")
	}
	await(t, a, func() bool { return a.online[b.id] != nil && a.cfg.Peers[b.id].Public == "" })
}
