package database

import (
	"cmp"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// The storage manifest describes the directory layout. SQLite user_version
// advances independently, including for a freshly staged V1 migration.
func upgradeExchange(tx *sql.Tx) error {
	_, err := tx.Exec(`
 ALTER TABLE change_log ADD COLUMN origin_seq INTEGER NOT NULL DEFAULT 0;
 UPDATE change_log SET origin_seq=seq;
 CREATE UNIQUE INDEX origin_order ON change_log(device_id,origin_seq);
 CREATE TABLE applying_remote (active INTEGER PRIMARY KEY CHECK(active=1));
 CREATE TABLE settings (id TEXT PRIMARY KEY, digest BLOB NOT NULL);
 CREATE TABLE chat_rollbacks(id TEXT PRIMARY KEY,session_key TEXT NOT NULL,cutoff INTEGER NOT NULL,old_tip TEXT NOT NULL);
 CREATE INDEX rollback_session ON chat_rollbacks(session_key);
 CREATE TABLE chat_branches(session_key TEXT NOT NULL, fork_id TEXT NOT NULL, branch_key TEXT NOT NULL UNIQUE, PRIMARY KEY(session_key,fork_id));
 CREATE VIEW record_versions AS SELECT c.* FROM change_log c WHERE revision=(
 SELECT max(revision) FROM change_log WHERE entity=c.entity AND record_id=c.record_id);
 PRAGMA user_version=3;`)
	if err != nil {
		return err
	}
	// V2 first inserts may have been produced by bulk migration. Never rank
	// unknown creation times above dated edits. Later edits/deletes keep log time.
	_, err = tx.Exec(`UPDATE change_log SET changed_ms=coalesce(CASE entity
 WHEN 'reading_progress' THEN (SELECT round(unixepoch(updated_at,'subsec')*1000) FROM reading_progress WHERE book_hash=record_id)
 WHEN 'chat_sessions' THEN (SELECT round(unixepoch(updated_at,'subsec')*1000) FROM chat_sessions WHERE key=record_id)
 WHEN 'chat_messages' THEN (SELECT round(unixepoch(json_extract(payload,'$.created_at'),'subsec')*1000) FROM chat_messages WHERE id=record_id)
 END,0) WHERE revision=1 AND operation='insert'`)
	if err != nil {
		return err
	}
	for _, table := range []string{"notes", "annotations", "highlights"} {
		_, err = tx.Exec(`UPDATE change_log SET changed_ms=max(0,cast(coalesce(json_extract(payload,'$.updatedAt'),json_extract(payload,'$.createdAt'),0) as integer))
 FROM `+table+` WHERE entity=? AND revision=1 AND operation='insert' AND record_id=book_hash||':'||id`, table)
		if err != nil {
			return err
		}
	}
	return createChangeTriggers(tx, true, false)
}

type Change struct {
	ID, Device, Entity, Record, Operation string
	OriginSeq, ChangedMS                  int64
}

// CompareVersion follows the same total order on every device.
func (c Change) CompareVersion(other Change) int {
	if n := cmp.Compare(c.ChangedMS, other.ChangedMS); n != 0 {
		return n
	}
	if n := strings.Compare(c.Device, other.Device); n != 0 {
		return n
	}
	return strings.Compare(c.ID, other.ID)
}

// Versions includes tombstones. An empty entity selects all record types.
func Versions(entity string) ([]Change, error) {
	var out []Change
	err := run(func(_ *Store, tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT change_id,device_id,entity,record_id,operation,origin_seq,changed_ms FROM record_versions WHERE ?='' OR entity=? ORDER BY seq`, entity, entity)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c Change
			if err = rows.Scan(&c.ID, &c.Device, &c.Entity, &c.Record, &c.Operation, &c.OriginSeq, &c.ChangedMS); err != nil {
				return err
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	return out, err
}

// applyRemote runs a resolved batch. The writer must apply only the supplied
// new changes, including dependent rows. Never suppress local writers outside
// this transaction. Failed batches roll back the guard and all metadata.
func applyRemote(db *sql.DB, batch []Change, write func(*sql.Tx, []Change) error) error {
	return transaction(db, func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO applying_remote VALUES(1)"); err != nil {
			return err
		}
		var fresh []Change
		for _, c := range batch {
			if c.ID == "" || c.Device == "" || c.Entity == "" || c.Record == "" || c.OriginSeq <= 0 || c.ChangedMS < 0 || (c.Operation != "insert" && c.Operation != "update" && c.Operation != "delete") {
				return errors.New("变更记录无效")
			}
			var prev Change
			err := tx.QueryRow("SELECT change_id,device_id,entity,record_id,operation,origin_seq,changed_ms FROM change_log WHERE change_id=?", c.ID).Scan(&prev.ID, &prev.Device, &prev.Entity, &prev.Record, &prev.Operation, &prev.OriginSeq, &prev.ChangedMS)
			if err == nil {
				if prev != c {
					return fmt.Errorf("变更标识冲突 %s", c.ID)
				}
				continue
			}
			if err != sql.ErrNoRows {
				return err
			}
			if _, err = tx.Exec("INSERT INTO devices VALUES(?,0) ON CONFLICT DO NOTHING", c.Device); err != nil {
				return err
			}
			r, err := tx.Exec(`INSERT INTO change_log(change_id,device_id,entity,record_id,operation,origin_seq,changed_ms,revision)
 SELECT ?,?,?,?,?,?,?,1+coalesce((SELECT max(revision) FROM change_log WHERE entity=? AND record_id=?),0)
 WHERE EXISTS(SELECT 1 FROM devices WHERE id=? AND local=0)`, c.ID, c.Device, c.Entity, c.Record, c.Operation, c.OriginSeq, c.ChangedMS, c.Entity, c.Record, c.Device)
			if err != nil {
				return err
			}
			if n, err := r.RowsAffected(); err != nil || n != 1 {
				return errors.New("外部变更不能冒用本机身份")
			}
			fresh = append(fresh, c)
		}
		if len(fresh) > 0 {
			if err := write(tx, fresh); err != nil {
				return err
			}
		}
		_, err := tx.Exec("DELETE FROM applying_remote")
		return err
	})
}

// branchKey binds the first divergent message to a local conversation.
// Appending more messages on that fork must reuse the existing mapping.
func branchKey(tx *sql.Tx, session, fork, candidate string) (string, error) {
	if session == "" || fork == "" || candidate == "" || candidate == session {
		return "", errors.New("无效的会话分支")
	}
	if _, err := tx.Exec("INSERT INTO chat_branches VALUES(?,?,?) ON CONFLICT(session_key,fork_id) DO NOTHING", session, fork, candidate); err != nil {
		return "", err
	}
	var key string
	err := tx.QueryRow("SELECT branch_key FROM chat_branches WHERE session_key=? AND fork_id=?", session, fork).Scan(&key)
	return key, err
}
