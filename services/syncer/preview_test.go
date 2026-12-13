package syncer

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"hreader/services/database"
	"hreader/services/exchange"
)

func fixture(t *testing.T, note, key string) groups {
	t.Helper()
	state := exchange.NewState()
	book := strings.Repeat("1", 40)
	common := strings.Repeat("2", 40)
	state.Records[exchange.Key{Entity: "books", ID: common}] = exchange.Record{Data: `{}`}
	state.Records[exchange.Key{Entity: "notes", ID: book + ":" + note}] = exchange.Record{
		Version: database.Change{ID: note, Device: note, Operation: "insert", ChangedMS: 1},
		Data:    `{"id":"` + note + `"}`,
	}
	state.Records[exchange.Key{Entity: "settings", ID: "api:profile:test"}] = exchange.Record{
		Data: `{"id":"test","provider":"openai","base_url":"https://example.invalid"}`,
	}
	state.Records[exchange.Key{Entity: "settings", ID: "api:key:test"}] = exchange.Record{
		Data: `"` + key + `"`,
	}
	out, err := pack(state, nil, []byte("synthetic session secret"))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestPreviewDifferencesAndStaleSummary(t *testing.T) {
	a, b := fixture(t, "a", "fake-credential-a"), fixture(t, "b", "fake-credential-b")
	as, bs := a.summary(), b.summary()
	payload := differences(a, bs)
	if len(payload) != 2 {
		t.Fatalf("unexpected groups: %d", len(payload))
	}
	body, err := json.Marshal(transfer{as, bs, payload})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(body, []byte("fake-credential")) {
		t.Fatal("credential appeared on wire")
	}
	service := &Service{load: func(context.Context, []byte) (groups, error) { return b, nil }}
	value, err := service.Handle(t.Context(), nil, "compare", body)
	if err != nil {
		t.Fatal(err)
	}
	reply := value.(comparison)
	remote, err := combine(a, bs, reply.Groups)
	if err != nil {
		t.Fatal(err)
	}
	local, err := compare(a, remote)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []Direction{local, reply.Changes} {
		if d.ByType["notes"].Added != 1 || len(d.KeyConflicts) != 1 || d.KeyConflicts[0].OtherHint != "••••" {
			t.Fatalf("unexpected preview: %+v", d)
		}
	}
	b = fixture(t, "changed", "fake-credential-b")
	value, err = service.Handle(t.Context(), nil, "compare", body)
	if err != nil {
		t.Fatal(err)
	}
	if value.(comparison).Groups != nil {
		t.Fatal("accepted a stale summary")
	}
}

func TestCaptureTwoDatabases(t *testing.T) {
	t.Cleanup(func() {
		if err := database.Close(); err != nil {
			t.Error(err)
		}
	})
	hash := strings.Repeat("a", 40)
	makeSnapshot := func(page int, withChat bool) groups {
		t.Helper()
		if err := database.Open(t.TempDir(), true); err != nil {
			t.Fatal(err)
		}
		if err := database.SaveProgress(hash, "/synthetic/location/QA.pdf", page); err != nil {
			t.Fatal(err)
		}
		if withChat {
			session := database.Session{Book: hash, ID: "conversation"}
			const img = "data:image/jpeg;base64,/9j/2Q=="
			payload := map[string]any{"session_id": "conversation", "messages": []any{map[string]any{
				"content": "QA message", "attachments": []string{img},
			}}}
			if err := session.Save(payload); err != nil {
				t.Fatal(err)
			}
		}
		g, err := capture(t.Context(), []byte("test only"))
		if err != nil {
			t.Fatal(err)
		}
		for _, data := range g {
			if bytes.Contains(data, []byte("/synthetic/location")) || bytes.Contains(data, []byte("base64,/9j/2Q==")) {
				t.Fatal("preview contains a local path or attachment contents")
			}
		}
		return g
	}
	a, b := makeSnapshot(1, false), makeSnapshot(2, true)
	preview, err := compare(a, b)
	if err != nil {
		t.Fatal(err)
	}
	if preview.ByType["chat_sessions"].Added != 1 || preview.AttachmentBytes != 4 {
		t.Fatalf("unexpected preview: %+v", preview)
	}
	after, err := capture(t.Context(), []byte("test only"))
	if err != nil {
		t.Fatal(err)
	}
	if summaryID(after.summary()) != summaryID(b.summary()) {
		t.Fatal("preview changed the open database")
	}
}

func TestSummaryVersionAndMetricsFollowSnapshot(t *testing.T) {
	if err := database.Open(t.TempDir(), true); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	s := New()
	ctx := t.Context()
	key := []byte("qa connection")
	summaryForPeer := func() snapshotSummary {
		v, err := s.Handle(ctx, key, "summary", json.RawMessage("true"))
		if err != nil {
			t.Fatal(err)
		}
		return v.(snapshotSummary)
	}
	cold := summaryForPeer()
	g, version, m, err := s.snapshot(ctx, key)
	if err != nil || cold.Metrics.Snapshots != 1 || version != cold.Version || m.Snapshots != 0 || m.CacheHits != 1 || summaryID(cold.Summary) != summaryID(g.summary()) {
		t.Fatalf("cold or reversed snapshot mismatch: %v, %+v", err, m)
	}
	if err := database.SaveProgress(strings.Repeat("a", 40), "/test.pdf", 2); err != nil {
		t.Fatal(err)
	}
	changed := summaryForPeer()
	if changed.Version == version || changed.Metrics.Snapshots != 1 || summaryID(changed.Summary) == summaryID(cold.Summary) {
		t.Fatal("version must describe the snapshot before the edit")
	}
	if again := summaryForPeer(); again.Metrics.Snapshots != 0 || again.Metrics.CacheHits != 1 {
		t.Fatal("unchanged summary rebuilt")
	}
	if _, _, m, err := s.snapshot(ctx, []byte("another connection")); err != nil || m.Snapshots != 1 {
		t.Fatal("snapshot reused across connections")
	}
}
