package database

import (
	"context"
	"database/sql"
	"encoding/json"
)

// SyncPendingConfig contains only operation identities and dependency IDs.
type SyncPendingConfig struct {
	Profile, PeerProfile string
	Local, Peer          map[string]Change
}

// DeferredRecords names session dependencies excluded from both write plans.
// StageSyncRound persists the corresponding gaps in the durable receipt.
type DeferredRecords map[string]map[string]bool

type SyncRoundPolicy struct {
	Deferred DeferredRecords
	Default  *SyncDefaultIntent
	// A nil Pending retains the existing index. An empty index replaces it.
	Pending *[]SyncPendingConfig
}

func upgradeSyncPendingConfig(tx *sql.Tx) error {
	_, err := tx.Exec(`
	CREATE TABLE sync_pending_configs (
	 local_id TEXT NOT NULL, peer_id TEXT NOT NULL, generation TEXT NOT NULL,
	 profile TEXT NOT NULL, refs TEXT NOT NULL CHECK(json_valid(refs)),
	 PRIMARY KEY(local_id,peer_id,generation,profile)
	);
	ALTER TABLE sync_configuration ADD COLUMN revision TEXT NOT NULL DEFAULT '';
	PRAGMA user_version=9;`)
	return err
}

func ReadSyncPendingCount(ctx context.Context, key SyncRoundKey) (int, error) {
	s, err := Current()
	if err != nil {
		return 0, err
	}
	var n int
	err = s.db.QueryRowContext(ctx, `SELECT count(*) FROM sync_pending_configs
	 WHERE local_id=? AND peer_id=? AND generation=?`, key.Local, key.Peer, key.Generation).Scan(&n)
	return n, err
}

func readSyncPendingConfigs(ctx context.Context, tx *sql.Tx, key SyncRoundKey) ([]SyncPendingConfig, error) {
	rows, err := tx.QueryContext(ctx, `SELECT refs FROM sync_pending_configs
	 WHERE local_id=? AND peer_id=? AND generation=?`, key.Local, key.Peer, key.Generation)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var configs []SyncPendingConfig
	for rows.Next() {
		var value []byte
		var pending SyncPendingConfig
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(value, &pending); err != nil {
			return nil, err
		}
		configs = append(configs, pending)
	}
	return configs, rows.Err()
}

func pendingConfigsForRound(ctx context.Context, tx *sql.Tx, key SyncRoundKey, policy SyncRoundPolicy) ([]SyncPendingConfig, error) {
	if policy.Pending != nil {
		return *policy.Pending, nil
	}
	return readSyncPendingConfigs(ctx, tx, key)
}

func replaceSyncPendingConfigs(ctx context.Context, tx *sql.Tx, key SyncRoundKey, configs []SyncPendingConfig) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM sync_pending_configs
	 WHERE local_id=? AND peer_id=? AND generation=?`, key.Local, key.Peer, key.Generation); err != nil {
		return err
	}
	for _, item := range configs {
		body, err := json.Marshal(item)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO sync_pending_configs VALUES(?,?,?,?,?)`,
			key.Local, key.Peer, key.Generation, item.Profile, string(body)); err != nil {
			return err
		}
	}
	return nil
}
