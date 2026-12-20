package network

import (
	"context"
	"encoding/json"
	"testing"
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
	if err := b.ShareLibrary(a.id, "qa", false); err != nil {
		t.Fatal(err)
	}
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
	if err := b.ShareLibrary(a.id, "qa", true); err != nil {
		t.Fatal(err)
	}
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
