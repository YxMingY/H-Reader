package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/google/uuid"
)

var ErrPreviewStale = errors.New("本机数据已变化，请重新预览")

const PromptFile = "data/prompts.json"

const journalName = ".import-recovery.json"

type journal struct {
	Token    string
	Previous map[string][]byte
}

func atomicFile(path string, b []byte) error {
	if b == nil {
		err := os.Remove(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".restore-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func portablePath(dir, name string) (string, error) {
	if name != "config/preferences.json" && name != "data/providers.json" && name != PromptFile {
		return "", fmt.Errorf("无效的配置路径")
	}
	return filepath.Join(filepath.Dir(dir), name), nil
}

type querier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// A durable undo journal precedes any JSON replacement. SQLite's receipt is
// written in the same transaction as the data, so recovery is idempotent.
func recoverImport(db querier, dir string) error {
	path := filepath.Join(dir, journalName)
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var j journal
	if err = json.Unmarshal(b, &j); err != nil {
		return err
	}
	var token string
	err = db.QueryRowContext(context.Background(), "SELECT token FROM import_receipt WHERE id=1").Scan(&token)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	if token != j.Token {
		for name, old := range j.Previous {
			target, err := portablePath(dir, name)
			if err != nil {
				return err
			}
			if err = atomicFile(target, old); err != nil {
				return err
			}
		}
	}
	return os.Remove(path)
}

// CommitImport holds the profile's sole writer through the stale check,
// database changes, JSON publication and journal cleanup.
func CommitImport(snap Snapshot, files map[string][]byte, apply func(*sql.Tx) error) error {
	return commitImport(context.Background(), snap, "", files, apply, false, "")
}

// CommitRestore invalidates synchronization metadata in the same transaction
// that publishes restored business data. Restore never imports peer metadata.
func CommitRestore(snap Snapshot, files map[string][]byte, apply func(*sql.Tx) error) error {
	return commitImport(context.Background(), snap, "", files, apply, true, "")
}

func commitImport(ctx context.Context, snap Snapshot, expected string, files map[string][]byte, apply func(*sql.Tx) error, restore bool, fromPeer string) error {
	s, err := Current()
	if err != nil {
		return err
	}
	if expected == "" && snap.Dir != s.dir {
		return ErrPreviewStale
	}
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err = recoverImport(conn, s.dir); err != nil {
		return err
	}
	if _, err = conn.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS import_receipt(id INTEGER PRIMARY KEY,token TEXT NOT NULL)"); err != nil {
		return err
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var expectedConfig string
	if expected != "" {
		version, actual, _, err := readProfileVersion(ctx, s, tx)
		if err != nil {
			return err
		}
		if expected != version.String() {
			return ErrPreviewStale
		}
		expectedConfig, snap.Files = version.Config, actual
	} else {
		var seq int64
		var device string
		if err = tx.QueryRow("SELECT id,(SELECT coalesce(max(seq),0) FROM change_log) FROM devices WHERE local=1").Scan(&device, &seq); err != nil {
			return err
		}
		if seq != snap.Sequence || device != snap.Device {
			return ErrPreviewStale
		}
	}
	j := journal{Token: uuid.NewString(), Previous: map[string][]byte{}}
	for name := range files {
		path, err := portablePath(s.dir, name)
		if err != nil {
			return err
		}
		old, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if string(old) != string(snap.Files[name]) {
			return ErrPreviewStale
		}
		j.Previous[name] = old
	}
	watch := watchCommittedChanges(tx)
	if err = applyPlan(tx, apply); err != nil {
		return err
	}
	if expectedConfig != "" {
		// Local publishers serialize via this connection. Recheck independent
		// file updates before publishing even if this plan has no config writes.
		version, _, _, err := readProfileVersion(ctx, s, tx)
		if err != nil {
			return err
		}
		if version.Config != expectedConfig {
			return ErrPreviewStale
		}
	}
	if restore {
		if err = resetSync(tx); err != nil {
			return err
		}
	}
	publish := watch.collect(tx, CommittedChanges{FromPeer: fromPeer, Restored: restore})
	if len(files) == 0 {
		err := tx.Commit()
		if err == nil {
			publish()
		}
		return err
	}
	if _, err = tx.Exec("INSERT OR REPLACE INTO import_receipt VALUES(1,?)", j.Token); err != nil {
		return err
	}
	b, err := json.Marshal(j)
	if err != nil {
		return err
	}
	if err = atomicFile(filepath.Join(s.dir, journalName), b); err != nil {
		return err
	}
	onSyncCommitPhase(ctx, "before-config")
	for name, b := range files {
		path, _ := portablePath(s.dir, name)
		if err = atomicFile(path, b); err != nil {
			break
		}
	}
	if err == nil {
		onSyncCommitPhase(ctx, "after-config")
		err = tx.Commit()
		if err == nil {
			publish()
			onSyncCommitPhase(ctx, "after-receipt")
		}
	} else {
		tx.Rollback()
	}
	return errors.Join(err, recoverImport(conn, s.dir))
}

// CommitSyncPlan verifies the exact business and configuration version in the
// same local writer transaction as the plan. Batch receipts belong in apply.
func CommitSyncPlan(ctx context.Context, expected string, apply func(*sql.Tx) error) error {
	if expected == "" {
		return ErrPreviewStale
	}
	return commitImport(ctx, Snapshot{}, expected, nil, apply, false, "")
}

func applyPlan(tx *sql.Tx, apply func(*sql.Tx) error) error {
	if _, err := tx.Exec("INSERT INTO applying_remote VALUES(1)"); err != nil {
		return err
	}
	if err := apply(tx); err != nil {
		return err
	}
	_, err := tx.Exec("DELETE FROM applying_remote")
	return err
}

type syncCommitPhaseKey struct{}

func onSyncCommitPhase(ctx context.Context, phase string) {
	if pause, ok := ctx.Value(syncCommitPhaseKey{}).(func(string)); ok {
		pause(phase)
	}
}
