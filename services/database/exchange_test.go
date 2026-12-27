package database

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpgradeExchange(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "data", "hreader.db")
	fixture(t, path, "")
	db, err := connect(path)
	if err != nil {
		t.Fatal(err)
	}
	hash := strings.Repeat("a", 40)
	err = transaction(db, func(tx *sql.Tx) error {
		if err := createSchema(tx); err != nil {
			return err
		}
		if err := ensureBook(tx, hash); err != nil {
			return err
		}
		if err := progress(tx, hash, 4, "2020-01-01T00:00:00Z"); err != nil {
			return err
		}
		for id, payload := range map[string]string{"unknown": "{}", "dated": `{"updatedAt":1234}`, "gone": "{}"} {
			if err := putRecord(tx, Notes, hash, id, []byte(payload), true); err != nil {
				return err
			}
		}
		_, err := tx.Exec("DELETE FROM notes WHERE id='gone'")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var device string
	if err = db.QueryRow("SELECT id FROM devices").Scan(&device); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		s := openTest(t, root, false)
		if scalar(t, s, "PRAGMA user_version") != 10 || scalar(t, s, "SELECT count(*) FROM change_log") != 6 {
			t.Fatal("upgrade changed history")
		}
		versions, err := Versions("")
		if err != nil || len(versions) != 5 {
			t.Fatal(versions, err)
		}
		for _, v := range versions {
			if v.Device != device || v.OriginSeq < 1 {
				t.Fatal(v)
			}
			switch v.Record {
			case hash + ":gone":
				if v.Operation != "delete" || v.ChangedMS <= 0 {
					t.Fatal(v)
				}
			case hash + ":dated":
				if v.ChangedMS != 1234 {
					t.Fatal(v)
				}
			case hash + ":unknown":
				if v.ChangedMS != 0 {
					t.Fatal(v)
				}
			case hash:
				if v.Entity == "reading_progress" && v.ChangedMS != 1577836800000 {
					t.Fatal(v)
				}
			}
		}
		if err := Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestExternalChangeAtomicReplay(t *testing.T) {
	s := openTest(t, t.TempDir(), true)
	hash := strings.Repeat("b", 40)
	c := Change{ID: "remote-id", Device: "other", Entity: "books", Record: hash, Operation: "insert", OriginSeq: 42, ChangedMS: 123}
	failure := errors.New("stop")
	err := applyRemote(s.db, []Change{c}, func(tx *sql.Tx, _ []Change) error {
		if err := ensureBook(tx, hash); err != nil {
			return err
		}
		return failure
	})
	if !errors.Is(err, failure) || scalar(t, s, "SELECT count(*) FROM books") != 0 || scalar(t, s, "SELECT count(*) FROM change_log") != 0 {
		t.Fatal(err)
	}
	writes := 0
	for range 10 {
		err = applyRemote(s.db, []Change{c}, func(tx *sql.Tx, fresh []Change) error {
			writes++
			return ensureBook(tx, fresh[0].Record)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	versions, err := Versions("")
	if err != nil || writes != 1 || len(versions) != 1 || versions[0] != c {
		t.Fatal(writes, versions, err)
	}
	if err = SaveProgress(hash, "x.pdf", 2); err != nil {
		t.Fatal(err)
	}
	if scalar(t, s, "SELECT min(origin_seq) FROM change_log WHERE device_id<>'other'") != 1 {
		t.Fatal("remote consumed local sequence")
	}
	c.ChangedMS++
	if applyRemote(s.db, []Change{c}, nil) == nil {
		t.Fatal("accepted conflicting change id")
	}
}

func TestExchangeRollbackAndBranch(t *testing.T) {
	s := openTest(t, t.TempDir(), true)
	session := Session{ID: "a"}
	for _, msgs := range [][]string{{"one", "two"}, {"one"}, {"one"}} {
		if err := session.Save(map[string]any{"session_id": "a", "messages": msgs}); err != nil {
			t.Fatal(err)
		}
	}
	if scalar(t, s, `SELECT count(*) FROM chat_rollbacks r JOIN change_log c ON c.record_id=r.old_tip WHERE r.cutoff=1 AND c.operation='delete'`) != 1 {
		t.Fatal("missing original tip or duplicate rollback")
	}
	err := transaction(s.db, func(tx *sql.Tx) error {
		for _, candidate := range []string{"first", "second"} {
			got, err := branchKey(tx, session.key(), "fork", candidate)
			if err != nil || got != "first" {
				return errors.New("unstable branch mapping")
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestSettingsReconciliation(t *testing.T) {
	s := openTest(t, t.TempDir(), true)
	entries := map[string]any{"key:a": "secret"}
	for range 2 {
		if err := TrackSettings("api", entries, nil); err != nil {
			t.Fatal(err)
		}
	}
	if scalar(t, s, "SELECT changed_ms FROM change_log") != 0 {
		t.Fatal("dated migration")
	}
	entries["key:a"] = "changed"
	if TrackSettings("api", entries, func() error { return errors.New("disk full") }) == nil {
		t.Fatal("expected error")
	}
	if scalar(t, s, "SELECT count(*) FROM change_log") != 1 {
		t.Fatal("committed failed write")
	}
	for _, e := range []map[string]any{entries, entries, nil} {
		if err := TrackSettings("api", e, func() error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	if scalar(t, s, "SELECT count(*) FROM change_log") != 3 || scalar(t, s, "SELECT count(*) FROM record_versions WHERE operation='delete'") != 1 {
		t.Fatal("settings history")
	}
}
