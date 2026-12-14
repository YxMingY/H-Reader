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
	if v := scalar(t, s, "PRAGMA user_version"); v != 7 {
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
	if _, err := StageSyncRound(t.Context(), syncCrashKey, syncCrashKey.Local, v.String(), []byte(`{"qa":"test-stage"}`)); err != nil {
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
