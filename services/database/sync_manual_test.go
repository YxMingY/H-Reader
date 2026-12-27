package database

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestManualSyncUpgradesAnExistingV6Profile(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "data", "hreader.db")
	fixture(t, path, "")
	db, err := connect(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = transaction(db, func(tx *sql.Tx) error {
		for _, upgrade := range []func(*sql.Tx) error{createSchema, upgradeExchange, upgradeSync, upgradeSyncRoutes, upgradeSyncConfig} {
			if err := upgrade(tx); err != nil {
				return err
			}
		}
		return ensureBook(tx, strings.Repeat("a", 40))
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	s := openTest(t, root, false)
	if v := scalar(t, s, "PRAGMA user_version"); v != 10 {
		t.Fatalf("upgraded schema version: %d", v)
	}
	if n := scalar(t, s, "SELECT count(*) FROM books"); n != 1 {
		t.Fatalf("book count: %d", n)
	}
	_ = Close()
	s = openTest(t, root, false)
	if n := scalar(t, s, "SELECT count(*) FROM sync_manual_rounds"); n != 0 {
		t.Fatalf("new round table has %d entries", n)
	}
}

func TestSyncCommitRechecksIndependentConfigInsideTransaction(t *testing.T) {
	root := t.TempDir()
	s := openTest(t, root, true)
	path := filepath.Join(root, "data", "providers.json")
	current, err := CurrentVersion(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	err = CommitSyncPlan(context.Background(), current.String(), func(tx *sql.Tx) error {
		if err := ensureBook(tx, strings.Repeat("a", 40)); err != nil {
			return err
		}
		return os.WriteFile(path, []byte(`{"version":2,"profiles":[]}`), 0600)
	})
	if !errors.Is(err, ErrPreviewStale) || scalar(t, s, "SELECT count(*) FROM books") != 0 {
		t.Fatalf("configuration write did not invalidate the transaction: %v", err)
	}
}

var syncCrashKey = SyncRoundKey{
	Local: "qa-a", Peer: "qa-b", Scope: FullSyncScope, Generation: "qa-pair",
	ID: "11111111-1111-4111-8111-111111111111", Manifest: strings.Repeat("a", 64),
}

const qaOldProviders = `{"version":2,"profiles":[]}`
const qaNewProviders = `{"version":2,"profiles":[{"id":"QA","provider":"openai","api_key":"synthetic"}]}`

func TestManualSyncCommitCrashFixture(t *testing.T) {
	root := os.Getenv("HREADER_SYNC_COMMIT_QA_ROOT")
	if root == "" {
		return
	}
	phase := os.Getenv("HREADER_SYNC_COMMIT_QA_PHASE")
	openTest(t, root, false)
	v, err := CurrentVersion(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := StageSyncRound(t.Context(), syncCrashKey, syncCrashKey.Local, v.String(), []byte(`{"qa":"test-stage"}`), 0); err != nil {
		t.Fatal(err)
	}
	peer := SyncRoundReceipt{Before: Version{Device: "qa-other-device", Config: strings.Repeat("a", 64), Epoch: "qa-peer"}}
	if err := RecordSyncPeerReady(t.Context(), syncCrashKey, peer); err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(t.Context(), syncCommitPhaseKey{}, func(reached string) {
		if reached == phase {
			os.Exit(77)
		}
	})
	_, err = CommitManualRound(ctx, syncCrashKey, map[string][]byte{"data/providers.json": []byte(qaNewProviders)},
		func(tx *sql.Tx, device string) error {
			return ensureBook(tx, strings.Repeat("b", 40))
		})
	t.Fatalf("requested crash point %q was not reached: %v", phase, err)
}

func TestManualSyncRecoversConfigurationAndReceiptAtCrashPoints(t *testing.T) {
	for _, phase := range []string{"before-config", "after-config", "after-receipt"} {
		t.Run(phase, func(t *testing.T) {
			root := t.TempDir()
			openTest(t, root, true)
			if err := Close(); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(root, "data", "providers.json")
			if err := os.WriteFile(path, []byte(qaOldProviders), 0600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestManualSyncCommitCrashFixture$")
			cmd.Env = append(os.Environ(), "HREADER_SYNC_COMMIT_QA_ROOT="+root, "HREADER_SYNC_COMMIT_QA_PHASE="+phase)
			if output, err := cmd.CombinedOutput(); err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 77 {
				t.Fatalf("crash process did not reach the requested point: %v %s", err, output)
			}
			s := openTest(t, root, false)
			state, providers, books := RoundPrepared, qaOldProviders, 0
			if phase == "after-receipt" {
				state, providers, books = RoundCommitted, qaNewProviders, 1
			}
			round, err := LookupSyncRound(t.Context(), syncCrashKey)
			if err != nil || round.State != state || scalar(t, s, "SELECT count(*) FROM books") != books {
				t.Fatalf("wrong durable result after %s: %s %v", phase, round.State, err)
			}
			got, err := os.ReadFile(path)
			if err != nil || string(got) != providers {
				t.Fatalf("unexpected configuration after recovery: %v", err)
			}
		})
	}
}

func TestReadingViewsCannotOverwriteNewerProgressOrResurrectDeletedDraftTargets(t *testing.T) {
	openTest(t, t.TempDir(), true)
	hash := strings.Repeat("a", 40)
	if err := SaveProgress(hash, "QA.pdf", 4); err != nil {
		t.Fatal(err)
	}
	old, err := ReadingStateFor(hash)
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveProgress(hash, "QA.pdf", 2); err != nil {
		t.Fatal(err)
	}
	if state, err := SaveProgressAtRevision(hash, "QA.pdf", 4, old.Revision); !errors.Is(err, ErrRecordChanged) || state.Page != 2 {
		t.Fatalf("old view changed the current progress: %+v, %v", state, err)
	}

	edit := func([]byte) (any, error) { return map[string]string{"text": "draft"}, nil }
	revision, err := ChangeRecordAtRevision(Notes, hash, "qa-note", "", edit)
	if err != nil || revision == "" {
		t.Fatalf("note did not receive a revision: %q %v", revision, err)
	}
	if err := ChangeRecord(Notes, hash, "qa-note", func([]byte) (any, error) { return nil, nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := ChangeRecordAtRevision(Notes, hash, "qa-note", revision, edit); !errors.Is(err, ErrRecordChanged) {
		t.Fatalf("stale note draft resurrected its deleted target: %v", err)
	}
	if _, err := ChangeRecordAtRevision(Notes, hash, "qa-copy", "", edit); err != nil {
		t.Fatalf("draft could not be saved as a new note: %v", err)
	}
}

func TestOnlyAffectedSessionsBlockManualSync(t *testing.T) {
	active := Session{Book: strings.Repeat("a", 40), ID: "qa"}
	done, err := active.BeginActivity()
	if err != nil {
		t.Fatal(err)
	}
	unrelated, err := ReserveSyncSessions([]string{"chat::unrelated"})
	if err != nil {
		t.Fatal(err)
	}
	unrelated()
	if _, err := ReserveSyncSessions([]string{active.key()}); !errors.Is(err, ErrSyncSessionActive) {
		t.Fatalf("active session was writable: %v", err)
	}
	done()
	release, err := ReserveSyncSessions([]string{active.key()})
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := active.BeginActivity(); !errors.Is(err, ErrSyncSessionActive) {
		t.Fatalf("a reply could start while its session was reserved for commit: %v", err)
	}
}

func TestBranchNumbersAreListOnly(t *testing.T) {
	openTest(t, t.TempDir(), true)
	for _, id := range []string{"original", "b", "a"} {
		if err := (Session{ID: id}).Save(map[string]any{"session_id": id, "title": "same"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := run(func(_ *Store, tx *sql.Tx) error {
		_, err := tx.Exec("INSERT INTO chat_branches VALUES('chat::original','first','chat::a'),('chat::original','second','chat::b')")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	rows, err := Headers[map[string]any]("", false)
	if err != nil || len(rows) != 3 {
		t.Fatal(err, len(rows))
	}
	for _, row := range rows {
		id := row["session_id"].(string)
		if row["title"] != "same" || row["branchNumber"] != map[string]any{"a": float64(1), "b": float64(2)}[id] {
			t.Fatal(row)
		}
		var saved map[string]any
		if err := (Session{ID: id}).Load(&saved); err != nil || saved["branchNumber"] != nil {
			t.Fatal("display metadata persisted", err)
		}
	}
}

func TestReadingQuitAndStaleView(t *testing.T) {
	openTest(t, t.TempDir(), true)
	hash := strings.Repeat("a", 40)
	old, err := BeginReading(hash, "test.pdf")
	if err != nil {
		t.Fatal(err)
	}
	current, err := BeginReading(hash, "test.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if current.State.BookHash != hash || current.State.Page != 1 || current.Token == old.Token {
		t.Fatal(current)
	}
	const viewport = `{"width":1200,"fit":false,"x":0.2,"y":0.4}`
	if err := TrackViewport(current.Token, 12, viewport); err != nil {
		t.Fatal(err)
	}
	if err := TrackReadingPage(current.Token, 12); err != nil {
		t.Fatal(err)
	}
	if err := EndReading(old.Token, 25); err != nil {
		t.Fatal(err)
	}
	if err := EndReading("", -1); err != nil {
		t.Fatal(err)
	}
	if err := EndReading(current.Token, 1); err != nil {
		t.Fatal(err)
	}
	if page, err := Progress(hash); err != nil || page != 12 {
		t.Fatal(page, err)
	}
	reopened, err := BeginReading(hash, "test.pdf")
	if err != nil || reopened.Viewport != viewport {
		t.Fatalf("viewport %v %v", reopened, err)
	}
}
