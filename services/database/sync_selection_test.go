package database

import (
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func seedSelection(t *testing.T, store *Store, version Version, start int64, cursors []Change) {
	t.Helper()
	if _, err := store.db.Exec(`INSERT INTO sync_relationships VALUES(?,?,?,?,?,?,?,?,?,?)`,
		"local-cert", "peer-cert", FullSyncScope, "both-confirmed", version.Epoch, "peer-epoch", start, 0, version.Config, "peer-config"); err != nil {
		t.Fatal(err)
	}
	for _, c := range cursors {
		if _, err := store.db.Exec(`INSERT INTO sync_cursors VALUES('local-cert','peer-cert','acknowledged',?,?,?,'[]')`, c.Device, c.OriginSeq, c.ID); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSelectSyncChangesRetainsEditsDeletesAndWithdrawals(t *testing.T) {
	ctx := t.Context()
	store := openTest(t, t.TempDir(), true)
	book := strings.Repeat("a", 40)
	note := func(text string) error {
		return ChangeRecord(Notes, book, "note", func([]byte) (any, error) {
			if text == "" {
				return nil, nil
			}
			return map[string]string{"text": text}, nil
		})
	}
	if err := note("first"); err != nil {
		t.Fatal(err)
	}
	session := Session{Book: book, ID: "chat"}
	save := func(contents ...string) error {
		messages := []map[string]string{}
		for _, content := range contents {
			messages = append(messages, map[string]string{"role": "user", "content": content})
		}
		return session.Save(map[string]any{"session_id": "chat", "messages": messages})
	}
	if err := save("common", "will be withdrawn"); err != nil {
		t.Fatal(err)
	}
	before, err := CurrentVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var tip Change
	if err = store.db.QueryRow("SELECT device_id,origin_seq,change_id FROM change_log ORDER BY seq DESC LIMIT 1").Scan(&tip.Device, &tip.OriginSeq, &tip.ID); err != nil {
		t.Fatal(err)
	}
	seedSelection(t, store, before, before.Sequence, []Change{tip})
	plan := func(v Version) (SyncSelection, error) {
		return SelectSyncChanges(ctx, "local-cert", "peer-cert", FullSyncScope, v)
	}
	empty, err := plan(before)
	if err != nil || len(empty.Changes) != 0 || empty.Pending != 0 {
		t.Fatal(empty, err)
	}
	for _, text := range []string{"second", "third", ""} {
		if err = note(text); err != nil {
			t.Fatal(err)
		}
	}
	if err = save("common"); err != nil {
		t.Fatal(err)
	}
	if _, err = plan(before); !errors.Is(err, ErrPreviewStale) {
		t.Fatal("accepted an upper bound from before the writes", err)
	}
	current, err := CurrentVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	selected, err := plan(current)
	if err != nil {
		t.Fatal(err)
	}
	var notes []string
	var withdrawn, deletedMessage bool
	for _, c := range selected.Changes {
		if c.Sequence <= before.Sequence || c.Sequence > current.Sequence || c.Device != tip.Device || c.ID == "" {
			t.Fatal(c)
		}
		switch c.Entity {
		case "notes":
			notes = append(notes, c.Operation)
		case "chat_rollbacks":
			withdrawn = c.Session == "chat:"+book+":chat"
		case "chat_messages":
			deletedMessage = c.Operation == "delete" && c.Session == "chat:"+book+":chat"
		}
	}
	if !reflect.DeepEqual(notes, []string{"update", "update", "delete"}) || !withdrawn || !deletedMessage {
		t.Fatalf("notes=%v withdrawal=%v deleted-message=%v", notes, withdrawn, deletedMessage)
	}
	if !reflect.DeepEqual(selected.Baseline, empty.Baseline) {
		t.Fatal("incremental preview mutated a confirmation cursor")
	}
	if _, err = SelectSyncChanges(ctx, "local-cert", "peer-cert", "different-scope", current); !errors.Is(err, ErrSyncBaselineUnavailable) {
		t.Fatal("range change reused a dated cursor", err)
	}
	if _, err = store.db.Exec("UPDATE sync_cursors SET tip='bogus-but-well-formed'"); err != nil {
		t.Fatal(err)
	}
	if _, err = plan(current); !errors.Is(err, ErrSyncBaselineUnavailable) {
		t.Fatal("checkpoint with altered change ID was accepted", err)
	}
}

func TestSyncSelectionGapAndThreeDeviceReplay(t *testing.T) {
	ctx := t.Context()
	a := openTest(t, t.TempDir(), true)
	hash := strings.Repeat("c", 40)
	if err := transaction(a.db, func(tx *sql.Tx) error {
		if err := ensureBook(tx, hash); err != nil {
			return err
		}
		return progress(tx, hash, 7, "2026-01-01T00:00:00Z")
	}); err != nil {
		t.Fatal(err)
	}
	original, err := Versions("")
	if err != nil || len(original) != 2 || original[0].OriginSeq != 1 || original[1].OriginSeq != 2 {
		t.Fatal(original, err)
	}
	// Close the active profile handle before changing to a separate device.
	if err = Close(); err != nil {
		t.Fatal(err)
	}
	b := openTest(t, t.TempDir(), true)
	upper, err := CurrentVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seedSelection(t, b, upper, upper.Sequence, nil)
	write := func(tx *sql.Tx, changes []Change) error {
		for _, c := range changes {
			if err := ensureBook(tx, hash); err != nil {
				return err
			}
			if c.Entity == "reading_progress" {
				if err := progress(tx, hash, 7, "2026-01-01T00:00:00Z"); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err = applyRemote(b.db, original[1:], write); err != nil {
		t.Fatal(err)
	}
	selectB := func() (SyncSelection, error) {
		now, err := CurrentVersion(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return SelectSyncChanges(ctx, "local-cert", "peer-cert", FullSyncScope, now)
	}
	if _, err = selectB(); !errors.Is(err, ErrSyncOriginGap) {
		t.Fatal("advanced across a missing source operation", err)
	}
	if err = applyRemote(b.db, original[:1], write); err != nil {
		t.Fatal(err)
	}
	selected, err := selectB()
	if err != nil || len(selected.Changes) != 2 {
		t.Fatal(selected, err)
	}
	var forwarded []Change
	for index, c := range selected.Changes {
		if c.Change != original[index] {
			t.Fatalf("source identity changed: %+v / %+v", c.Change, original[index])
		}
		forwarded = append(forwarded, c.Change)
	}
	if selected.Changes[0].Sequence <= selected.Changes[1].Sequence {
		t.Fatal("fixture did not exercise out-of-order insertion")
	}
	if err = Close(); err != nil {
		t.Fatal(err)
	}
	c := openTest(t, t.TempDir(), true)
	if err = applyRemote(c.db, forwarded, write); err != nil {
		t.Fatal(err)
	}
	before, err := CurrentVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = applyRemote(c.db, original, func(*sql.Tx, []Change) error {
		return errors.New("direct replay tried to reapply forwarded history")
	}); err != nil {
		t.Fatal(err)
	}
	after, err := CurrentVersion(ctx)
	if err != nil || before != after {
		t.Fatal(before, after, err)
	}
}

func TestSelectSyncChangesPreservesPendingConfiguration(t *testing.T) {
	store := openTest(t, t.TempDir(), true)
	if err := TrackSettings("api", map[string]any{"key:qa": "synthetic-key"}, nil); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	before, err := CurrentVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seedSelection(t, store, before, before.Sequence, nil)
	if _, err = store.db.Exec(`INSERT INTO sync_cursors VALUES('local-cert','peer-cert','acknowledged',?,0,'',
		'[{"From":1,"Through":1,"Reason":"configuration"}]')`, before.Device); err != nil {
		t.Fatal(err)
	}
	plan := func(v Version) SyncSelection {
		t.Helper()
		p, err := SelectSyncChanges(ctx, "local-cert", "peer-cert", FullSyncScope, v)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	empty := plan(before)
	if empty.Pending != 1 || len(empty.Changes) != 0 {
		t.Fatal("quiet round did not retain the outstanding setting", empty)
	}
	if err = ChangeRecord(Notes, strings.Repeat("d", 40), "after-pending", func([]byte) (any, error) {
		return map[string]string{"text": "ordinary operation after a configuration gap"}, nil
	}); err != nil {
		t.Fatal(err)
	}
	later, err := CurrentVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	delta := plan(later)
	if delta.Pending != 1 || len(delta.Changes) != 2 ||
		delta.Changes[0].Entity != "books" || delta.Changes[1].Entity != "notes" ||
		!reflect.DeepEqual(delta.Baseline, empty.Baseline) {
		t.Fatal("unresolved configuration swallowed subsequent operations or moved the cursor", delta)
	}
}
