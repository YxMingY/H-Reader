package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

const FullSyncScope = "full:v1"

func upgradeSync(tx *sql.Tx) error {
	_, err := tx.Exec(`
	CREATE TABLE sync_profile (
	 id INTEGER PRIMARY KEY CHECK(id=1), epoch TEXT NOT NULL,
	 config_secret BLOB NOT NULL CHECK(length(config_secret)=32)
	);
	INSERT INTO sync_profile VALUES(1,lower(hex(randomblob(16))),randomblob(32));
	CREATE TABLE sync_relationships (
	 local_id TEXT NOT NULL, peer_id TEXT NOT NULL, scope TEXT NOT NULL,
	 common TEXT NOT NULL, local_epoch TEXT NOT NULL, peer_epoch TEXT NOT NULL,
	 local_seq INTEGER NOT NULL CHECK(local_seq>=0), peer_seq INTEGER NOT NULL CHECK(peer_seq>=0),
	 local_config TEXT NOT NULL, peer_config TEXT NOT NULL,
	 PRIMARY KEY(local_id,peer_id), CHECK(local_id<>peer_id)
	);
	CREATE TABLE sync_cursors (
	 local_id TEXT NOT NULL, peer_id TEXT NOT NULL, direction TEXT NOT NULL CHECK(direction IN ('received','acknowledged')),
	 origin_id TEXT NOT NULL, continuous INTEGER NOT NULL CHECK(continuous>=0),
	 tip TEXT NOT NULL, gaps TEXT NOT NULL CHECK(json_valid(gaps)),
	 PRIMARY KEY(local_id,peer_id,direction,origin_id),
	 FOREIGN KEY(local_id,peer_id) REFERENCES sync_relationships ON DELETE CASCADE
	);
	CREATE TABLE sync_batches (
	 local_id TEXT NOT NULL, peer_id TEXT NOT NULL, scope TEXT NOT NULL,
	 direction TEXT NOT NULL CHECK(direction IN ('received','acknowledged')),
	 batch_id TEXT NOT NULL, manifest TEXT NOT NULL,
	 state TEXT NOT NULL CHECK(state IN ('prepared','committed','acknowledged')),
	 PRIMARY KEY(local_id,peer_id,scope,direction,batch_id)
	);
	PRAGMA user_version=4;`)
	return err
}

func resetSync(tx *sql.Tx) error {
	_, err := tx.Exec(`DELETE FROM sync_pending_configs; DELETE FROM sync_defaults; DELETE FROM sync_relationships; DELETE FROM sync_batches; DELETE FROM sync_manual_rounds;
		UPDATE sync_profile SET epoch=lower(hex(randomblob(16))),config_secret=randomblob(32) WHERE id=1`)
	return err
}

func RevokeSyncPeer(local, peer string) error {
	return run(func(_ *Store, tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM sync_pending_configs WHERE local_id=? AND peer_id=?", local, peer); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM sync_defaults WHERE local_id=? AND peer_id=?", local, peer); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM sync_relationships WHERE local_id=? AND peer_id=?", local, peer); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM sync_manual_rounds WHERE local_id=? AND peer_id=?", local, peer); err != nil {
			return err
		}
		_, err := tx.Exec("DELETE FROM sync_batches WHERE local_id=? AND peer_id=?", local, peer)
		return err
	})
}

type SyncGap struct {
	From, Through int64
	Reason        string
}

type SyncCursor struct {
	Continuous int64
	Tip        string
	Gaps       []SyncGap
}

type SyncBaseline struct {
	DeferredReading         string
	Common                  string
	LocalEpoch, PeerEpoch   string
	LocalSeq, PeerSeq       int64
	LocalConfig, PeerConfig string
	Received, Acknowledged  map[string]SyncCursor
}

var ErrSyncBaselineUnavailable = errors.New("同步基线不可用")

// ReadSyncBaseline never establishes a baseline. A cursor produced by an old
// schema is untrusted, even if its largest observed sequence happens to match.
func ReadSyncBaseline(ctx context.Context, local, peer, scope string, version Version) (SyncBaseline, error) {
	if local == "" || peer == "" || scope == "" || local == peer {
		return SyncBaseline{}, ErrSyncBaselineUnavailable
	}
	store, err := Current()
	if err != nil {
		return SyncBaseline{}, err
	}
	tx, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return SyncBaseline{}, err
	}
	defer tx.Rollback()
	return readSyncBaseline(ctx, tx, local, peer, scope, version)
}

func readSyncBaseline(ctx context.Context, tx *sql.Tx, local, peer, scope string, version Version) (SyncBaseline, error) {
	var b SyncBaseline
	err := tx.QueryRowContext(ctx, `SELECT common,local_epoch,peer_epoch,local_seq,peer_seq,local_config,peer_config,
        coalesce((SELECT json_extract(r.receipt,'$.Before.Reading') FROM sync_manual_rounds r
        WHERE r.local_id=b.local_id AND r.peer_id=b.peer_id AND r.scope=b.scope AND r.manifest=b.common AND r.state='confirmed'
        AND json_extract(r.receipt,'$.Before.Reading')=json_extract(r.peer_receipt,'$.Before.Reading') LIMIT 1),'')
		FROM sync_relationships b WHERE local_id=? AND peer_id=? AND scope=?`, local, peer, scope).Scan(
		&b.Common, &b.LocalEpoch, &b.PeerEpoch, &b.LocalSeq, &b.PeerSeq, &b.LocalConfig, &b.PeerConfig, &b.DeferredReading)
	if errors.Is(err, sql.ErrNoRows) {
		return SyncBaseline{}, ErrSyncBaselineUnavailable
	}
	if err != nil {
		return SyncBaseline{}, err
	}
	if b.Common == "" || b.LocalEpoch == "" || b.PeerEpoch == "" || b.LocalEpoch != version.Epoch || b.LocalSeq > version.Sequence || b.LocalConfig == "" || b.PeerConfig == "" {
		return SyncBaseline{}, ErrSyncBaselineUnavailable
	}
	b.Received, b.Acknowledged = map[string]SyncCursor{}, map[string]SyncCursor{}
	rows, err := tx.QueryContext(ctx, `SELECT direction,origin_id,continuous,tip,gaps FROM sync_cursors
		WHERE local_id=? AND peer_id=?`, local, peer)
	if err != nil {
		return SyncBaseline{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var direction, origin string
		var gaps []byte
		var cursor SyncCursor
		if err = rows.Scan(&direction, &origin, &cursor.Continuous, &cursor.Tip, &gaps); err != nil {
			return SyncBaseline{}, err
		}
		if err = json.Unmarshal(gaps, &cursor.Gaps); err != nil || !validSyncCursor(origin, cursor) {
			return SyncBaseline{}, ErrSyncBaselineUnavailable
		}
		if direction == "received" {
			b.Received[origin] = cursor
		} else {
			b.Acknowledged[origin] = cursor
		}
	}
	return b, rows.Err()
}

func validSyncCursor(origin string, cursor SyncCursor) bool {
	if origin == "" || cursor.Continuous < 0 || (cursor.Continuous == 0) != (cursor.Tip == "") {
		return false
	}
	previous := cursor.Continuous
	for _, gap := range cursor.Gaps {
		if gap.From <= previous || gap.Through < gap.From || gap.Reason == "" {
			return false
		}
		previous = gap.Through
	}
	return true
}

// advanceSyncBatch is a transaction boundary for the future commit service.
// The caller must publish business changes, attachments and recoverable config
// before recording a committed receipt. Reusing an ID requires the same manifest.
func advanceSyncBatch(tx *sql.Tx, local, peer, scope, direction, id, manifest, next string) error {
	if local == "" || peer == "" || local == peer || scope == "" || id == "" || manifest == "" {
		return errors.New("无效的同步批次")
	}
	var before, saved string
	err := tx.QueryRow(`SELECT manifest,state FROM sync_batches
		WHERE local_id=? AND peer_id=? AND scope=? AND direction=? AND batch_id=?`, local, peer, scope, direction, id).Scan(&saved, &before)
	if errors.Is(err, sql.ErrNoRows) && next == "prepared" {
		_, err = tx.Exec("INSERT INTO sync_batches VALUES(?,?,?,?,?,?,?)", local, peer, scope, direction, id, manifest, next)
		return err
	}
	if err != nil {
		return err
	}
	if saved != manifest {
		return errors.New("同步批次标识冲突")
	}
	rank := map[string]int{"prepared": 1, "committed": 2, "acknowledged": 3}
	if rank[next] == 0 || rank[next] > rank[before]+1 {
		return errors.New("无效的同步批次状态转换")
	}
	if rank[next] <= rank[before] {
		return nil
	}
	_, err = tx.Exec(`UPDATE sync_batches SET state=? WHERE local_id=? AND peer_id=? AND scope=? AND direction=? AND batch_id=?`,
		next, local, peer, scope, direction, id)
	return err
}
