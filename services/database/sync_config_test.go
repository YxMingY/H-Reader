package database

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSyncConfigEvidenceRemainsLocalAndRevocable(t *testing.T) {
	root := t.TempDir()
	store := openTest(t, root, true)
	ctx := t.Context()
	before, err := CurrentVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seedSelection(t, store, before, before.Sequence, nil)
	const key = "api:key:qa"
	const fixture = `["custom","https://example.invalid","synthetic-key-one"]`
	values := map[string]string{key: fixture}
	if err := transaction(store.db, func(tx *sql.Tx) error {
		return setSyncConfiguration(tx, "local-cert", "peer-cert", "both-confirmed", values)
	}); err != nil {
		t.Fatal(err)
	}
	read := func(v Version) SyncConfiguration {
		t.Helper()
		cfg, err := ReadSyncConfiguration(ctx, "local-cert", "peer-cert", "both-confirmed", v.String())
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	evidence := read(before)
	first := evidence.Matches(values)
	if !first[key] {
		t.Fatal("matching certified value was not recognized")
	}
	for _, change := range []string{
		`["custom","https://replacement.invalid","synthetic-key-one"]`,
		`["custom","https://example.invalid","synthetic-key-two"]`,
	} {
		match, known := evidence.Matches(map[string]string{key: change})[key]
		if match || !known {
			t.Fatal("different interface or credential recognized as common")
		}
	}
	wire, err := json.Marshal(first)
	if err != nil || string(wire) != `{"api:key:qa":true}` {
		t.Fatal("evidence transmitted extra material", err)
	}
	if err = os.WriteFile(filepath.Join(root, "data", "providers.json"), []byte(`{"profiles":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = ReadSyncConfiguration(ctx, "local-cert", "peer-cert", "both-confirmed", before.String()); !errors.Is(err, ErrPreviewStale) {
		t.Fatal("old token reused after independent file write", err)
	}
	current, err := CurrentVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !read(current).Matches(values)[key] {
		t.Fatal("unrelated snapshot version invalidated per-config evidence")
	}
	if err = RevokeSyncPeer("local-cert", "peer-cert"); err != nil {
		t.Fatal(err)
	}
	if scalar(t, store, "SELECT count(*) FROM sync_configuration") != 0 {
		t.Fatal("config tags survived revocation")
	}
}
