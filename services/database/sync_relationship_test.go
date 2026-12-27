package database

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSyncRelationshipUpgradeAndRestore(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	path := filepath.Join(root, "data", "hreader.db")
	fixture(t, path, "")
	db, err := connect(path)
	if err != nil {
		t.Fatal(err)
	}
	hash := strings.Repeat("a", 40)
	if err = transaction(db, func(tx *sql.Tx) error {
		if err := createSchema(tx); err != nil {
			return err
		}
		return upgradeExchange(tx)
	}); err != nil {
		t.Fatal(err)
	}
	original := Change{ID: "synthetic-a-42", Device: "synthetic-a", Entity: "books", Record: hash, Operation: "insert", OriginSeq: 42, ChangedMS: 123}
	if err = applyRemote(db, []Change{original}, func(tx *sql.Tx, _ []Change) error { return ensureBook(tx, hash) }); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO sync_peers VALUES('remote','synthetic-a',42)"); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}

	s := openTest(t, root, false)
	if scalar(t, s, "PRAGMA user_version") != 10 {
		t.Fatal("V3 did not upgrade")
	}
	versions, err := Versions("")
	if err != nil || !reflect.DeepEqual(versions, []Change{original}) {
		t.Fatal(versions, err)
	}
	version, err := CurrentVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	read := func(scope string, version Version) (SyncBaseline, error) {
		return ReadSyncBaseline(ctx, "local-cert", "remote-cert", scope, version)
	}
	if _, err := read(FullSyncScope, version); !errors.Is(err, ErrSyncBaselineUnavailable) {
		t.Fatal("legacy maximum unexpectedly trusted", err)
	}
	seed := func() {
		t.Helper()
		if _, err := s.db.Exec(`INSERT INTO sync_relationships VALUES(?,?,?,?,?,?,?,?,?,?)`,
			"local-cert", "remote-cert", FullSyncScope, "common-1", version.Epoch, "remote-epoch", version.Sequence, 1, version.Config, "remote-config"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec(`INSERT INTO sync_cursors VALUES('local-cert','remote-cert','received','synthetic-a',0,'','[{"From":1,"Through":41,"Reason":"unknown"}]')`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec(`INSERT INTO sync_cursors VALUES('local-cert','remote-cert','acknowledged','synthetic-a',42,?,'[]')`, original.ID); err != nil {
			t.Fatal(err)
		}
	}
	seed()
	before, err := read(FullSyncScope, version)
	if err != nil || before.Received[original.Device].Continuous != 0 || before.Acknowledged[original.Device].Continuous != 42 {
		t.Fatal(before, err)
	}
	// Reopen a V7 profile with a confirmed relationship through the V8 upgrade.
	if _, err = s.db.Exec("ALTER TABLE sync_configuration DROP COLUMN revision; DROP TABLE sync_pending_configs; DROP TABLE sync_defaults; PRAGMA user_version=7;"); err != nil {
		t.Fatal(err)
	}
	if err = Close(); err != nil {
		t.Fatal(err)
	}
	s = openTest(t, root, false)
	setting, err := ReadSyncDefault(ctx, SyncRoundKey{Local: "local-cert", Peer: "remote-cert", Generation: "existing-pair"})
	if err != nil || setting != (SyncDefault{}) {
		t.Fatal(setting, err)
	}
	reopened, err := CurrentVersion(ctx)
	if err != nil || reopened != version {
		t.Fatal(reopened, err)
	}
	after, err := read(FullSyncScope, reopened)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal(after, err)
	}
	if _, err = read("one-book:v1", reopened); !errors.Is(err, ErrSyncBaselineUnavailable) {
		t.Fatal("different scope reused the old baseline", err)
	}
	if _, err = s.db.Exec("UPDATE sync_cursors SET tip='' WHERE direction='acknowledged'"); err != nil {
		t.Fatal(err)
	}
	if _, err = read(FullSyncScope, reopened); !errors.Is(err, ErrSyncBaselineUnavailable) {
		t.Fatal("damaged cursor was accepted", err)
	}
	if err = RevokeSyncPeer("local-cert", "remote-cert"); err != nil {
		t.Fatal(err)
	}
	if scalar(t, s, "SELECT count(*) FROM sync_cursors") != 0 {
		t.Fatal("revocation left cursors")
	}
	seed()
	snapshot := filepath.Join(t.TempDir(), "portable.db")
	if err = os.WriteFile(snapshot, nil, 0600); err != nil {
		t.Fatal(err)
	}
	snap, err := SnapshotTo(ctx, snapshot, nil, true, true)
	if err != nil {
		t.Fatal(err)
	}
	db, err = connect(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var leaked int
	if err = db.QueryRow("SELECT count(*) FROM sqlite_master WHERE name GLOB 'sync_*'").Scan(&leaked); err != nil || leaked != 0 {
		t.Fatal(leaked, err)
	}
	abort := errors.New("synthetic rollback")
	if err = CommitRestore(snap, nil, func(*sql.Tx) error { return abort }); !errors.Is(err, abort) {
		t.Fatal(err)
	}
	if _, err = read(FullSyncScope, reopened); err != nil {
		t.Fatal("failed restore revoked baseline", err)
	}
	if err = CommitRestore(snap, nil, func(*sql.Tx) error { return nil }); err != nil {
		t.Fatal(err)
	}
	restored, err := CurrentVersion(ctx)
	if err != nil || restored.Epoch == reopened.Epoch || restored.Config == reopened.Config || restored.Sequence != reopened.Sequence {
		t.Fatal(restored, err)
	}
	if _, err = read(FullSyncScope, restored); !errors.Is(err, ErrSyncBaselineUnavailable) {
		t.Fatal("restore kept a baseline", err)
	}
}

func TestSyncBatchTransitionAndReplay(t *testing.T) {
	store := openTest(t, t.TempDir(), true)
	transition := func(tx *sql.Tx, manifest, state string) error {
		return advanceSyncBatch(tx, "local", "remote", FullSyncScope, "received", "batch-1", manifest, state)
	}
	err := transaction(store.db, func(tx *sql.Tx) error {
		for _, state := range []string{"prepared", "prepared", "committed", "committed", "acknowledged", "prepared"} {
			if err := transition(tx, "manifest-1", state); err != nil {
				return err
			}
		}
		if transition(tx, "manifest-2", "prepared") == nil {
			t.Fatal("reused ID with a different manifest")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if scalar(t, store, "SELECT count(*) FROM sync_batches WHERE state='acknowledged'") != 1 {
		t.Fatal("receipt was duplicated or rewound")
	}
	if err = RevokeSyncPeer("local", "remote"); err != nil {
		t.Fatal(err)
	}
	if scalar(t, store, "SELECT count(*) FROM sync_batches") != 0 {
		t.Fatal("revocation left batch metadata")
	}
}
