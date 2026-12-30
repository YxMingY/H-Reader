package network

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestPeerLibraryGrant(t *testing.T) {
	handler := func(ctx context.Context, _ []byte, _ string, _ json.RawMessage) (any, error) {
		return ChannelFromContext(ctx).Shares("qa"), nil
	}
	a, b := instance(t, "", handler), instance(t, "", handler)
	left, right := dialTestPair(t, a, b, b.port)
	check := func(c *Channel, want bool) {
		t.Helper()
		var got bool
		if err := c.Call(t.Context(), "library.list", struct{}{}, &got); err != nil || got != want {
			t.Fatalf("wanted %t got %t err %v", want, got, err)
		}
	}
	check(left, true)
	if err := b.SetAccess(a.id, []string{"new"}, true, true, nil); err != nil {
		t.Fatal(err)
	}
	if right.SyncAllowed() || right.Shares("qa") {
		t.Fatal("stale channel still authorized")
	}
	await(t, a, func() bool { return a.online[b.id] != nil && a.online[b.id].rpc != left })
	await(t, b, func() bool { return b.online[a.id] != nil && b.online[a.id].rpc != right })
	left, _ = a.PreviewChannel(b.id)
	right, _ = b.PreviewChannel(a.id)
	check(left, false)
	check(right, true)
	b.Lock()
	cfg, _, err := load(b.path)
	b.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	peer := cfg.Peers[a.id]
	if peer.sharesLibrary("qa") || !peer.sharesLibrary("new") {
		t.Fatal(peer)
	}
	if err := b.SetAccess(a.id, []string{"qa"}, true, true, nil); err != nil {
		t.Fatal(err)
	}
	await(t, a, func() bool { return a.online[b.id] != nil && a.online[b.id].rpc != left })
	left, _ = a.PreviewChannel(b.id)
	check(left, true)
}

func TestLegacyLibraryDefaults(t *testing.T) {
	for _, raw := range []string{`{"Name":"none"}`, `{"Name":"some","Shared":"qa"}`} {
		var peer Peer
		if err := json.Unmarshal([]byte(raw), &peer); err != nil {
			t.Fatal(err)
		}
		if !peer.sharesLibrary("qa") || !peer.sharesLibrary("private") {
			t.Fatal(peer)
		}
	}
}

func TestLibraryChatGrants(t *testing.T) {
	handler := func(ctx context.Context, _ []byte, _ string, _ json.RawMessage) (any, error) {
		return ChannelFromContext(ctx).ChatMode("qa"), nil
	}
	a, b := instance(t, "", handler), instance(t, "", handler)
	left, right := dialTestPair(t, a, b, b.port)
	if right.ChatMode("qa") != "write" || right.ChatMode("private") != "" {
		t.Fatal("unexpected library permissions")
	}
	if err := b.SetAccess(a.id, []string{"new"}, true, true, nil); err != nil {
		t.Fatal(err)
	}
	if right.ChatMode("qa") != "" || right.Shares("qa") {
		t.Fatal("revoked access on old channel")
	}
	await(t, a, func() bool { return a.online[b.id] != nil && a.online[b.id].rpc != left })
	next, _ := b.PreviewChannel(a.id)
	if next.ChatMode("qa") != "" || next.ChatMode("new") != "write" {
		t.Fatal("unexpected grant after reconnect")
	}
}

func TestPairAccessMatrix(t *testing.T) {
	type choice struct{ allow, auto bool }
	options := []choice{{}, {true, false}, {true, true}}
	for _, x := range options {
		for _, y := range options {
			t.Run(fmt.Sprintf("%v-%v", x, y), func(t *testing.T) {
				a, b := instance(t, "", echoModern), instance(t, "", echoModern)
				if err := a.Connect("127.0.0.1", b.port); err != nil {
					t.Fatal(err)
				}
				first, second := pending(t, a), pending(t, b)
				if err := a.Decide(first.Token, true, []string{"a"}, x.allow, x.auto); err != nil {
					t.Fatal(err)
				}
				if _, err := a.SyncChannel(b.id); err == nil {
					t.Fatal("single confirmation")
				}
				if err := b.Decide(second.Token, true, []string{"b"}, y.allow, y.auto); err != nil {
					t.Fatal(err)
				}
				await(t, a, func() bool { return a.online[b.id] != nil })
				await(t, b, func() bool { return b.online[a.id] != nil })
				left, _ := a.PreviewChannel(b.id)
				right, _ := b.PreviewChannel(a.id)
				if left.ChatMode("a") != "write" || right.ChatMode("b") != "write" || left.Shares("b") || right.Shares("a") || left.Shares("new") {
					t.Fatal("unexpected library access")
				}
				for _, ch := range []*Channel{left, right} {
					if ch.SyncAllowed() != (x.allow && y.allow) || ch.AutoAllowed() != (x.auto && y.auto) {
						t.Fatal("incorrect bilateral authorization")
					}
					for _, method := range []string{"summary", "defaultSync.state", "write.credentials", "write.commit"} {
						var response string
						err := ch.Call(t.Context(), method, "test", &response)
						if (err == nil) != (x.allow && y.allow) {
							t.Fatal(method, err)
						}
					}
				}
			})
		}
	}
}

func TestAccessRevocationCancelsInFlightAndReconnects(t *testing.T) {
	started := make(chan struct{})
	handler := func(ctx context.Context, _ []byte, _ string, _ json.RawMessage) (any, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	a, b := instance(t, "", echoModern), instance(t, "", handler)
	left, right := dialTestPair(t, a, b, b.port)
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	result := make(chan error, 1)
	go func() { var out string; result <- left.Call(ctx, "write.credentials", nil, &out) }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := b.SetAccess(a.id, nil, false, true, nil); err != nil {
		t.Fatal(err)
	}
	if right.SyncAllowed() || right.AutoAllowed() || right.Shares("qa") || right.WithWriteAuthorization(func() error { return nil }) == nil {
		t.Fatal("revoked channel still active")
	}
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("received revoked data")
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	await(t, a, func() bool { return a.online[b.id] != nil && a.online[b.id].rpc != left })
	if _, err := a.SyncChannel(b.id); err == nil {
		t.Fatal("reconnect bypassed denial")
	}
	if err := b.SetAccess(a.id, []string{"qa"}, true, false, nil); err != nil {
		t.Fatal(err)
	}
	await(t, a, func() bool { return a.online[b.id] != nil && a.online[b.id].rpc.SyncAllowed() })
	next, err := a.SyncChannel(b.id)
	if err != nil || next.AutoAllowed() {
		t.Fatal("manual recovery failed", err)
	}
}

func TestLegacyPeerCannotAuthorizeSync(t *testing.T) {
	a, b := instance(t, "", echoModern), instance(t, "", echoModern)
	a.Lock()
	err := a.savePeer(b.id, Peer{Name: "QA old", Generation: "legacy", Chats: "qa:read", Excluded: "private"})
	a.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{
		Certificates: []tls.Certificate{b.cert}, InsecureSkipVerify: true,
		VerifyConnection: func(s tls.ConnectionState) error {
			if fingerprint(s.PeerCertificates[0]) != a.id {
				return mismatch
			}
			return nil
		},
	}}}
	conn, response, err := websocket.Dial(ctx, fmt.Sprintf("wss://127.0.0.1:%d%s", a.port, route), &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	var server hello
	if err := wsjson.Read(ctx, conn, &server); err != nil {
		t.Fatal(err)
	}
	if err := wsjson.Write(ctx, conn, hello{Name: "QA old", Port: b.port, Trusted: true, Preview: 1, PreviewMax: 3, Library: 1, WriteMax: 3}); err != nil {
		t.Fatal(err)
	}
	await(t, a, func() bool { return a.online[b.id] != nil })
	ch, err := a.PreviewChannel(b.id)
	if err != nil || ch.ChatMode("qa") != "read" || ch.ChatMode("new") != "" || ch.Shares("private") || ch.SyncAllowed() {
		t.Fatal("legacy permissions changed", err)
	}
	secret, err := response.TLS.ExportKeyingMaterial("hreader preview v1", nil, 32)
	if err != nil {
		t.Fatal(err)
	}
	legacy := newChannel(ctx, conn, secret, b.id < a.id, 3)
	legacy.syncEnabled = true
	go legacy.serve(echoModern)
	for _, method := range []string{"preview.begin", "summary", "write.credentials", "write.commit"} {
		var got string
		if err := legacy.Call(ctx, method, "test", &got); err == nil || err.Error() != ErrSyncWriteUnavailable.Error() {
			t.Fatal(method, err)
		}
	}
	if err := a.SetAccess(b.id, []string{"qa"}, true, true, nil); err != nil {
		t.Fatal(err)
	}
	if ch.Shares("qa") || ch.SyncAllowed() {
		t.Fatal("pre-migration link survived")
	}
}
