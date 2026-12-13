package database

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
)

func upgradeSyncConfig(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE TABLE sync_configuration (
		local_id TEXT NOT NULL, peer_id TEXT NOT NULL, record_id TEXT NOT NULL,
		fingerprint BLOB NOT NULL CHECK(length(fingerprint)=32),
		PRIMARY KEY(local_id,peer_id,record_id),
		FOREIGN KEY(local_id,peer_id) REFERENCES sync_relationships ON DELETE CASCADE
	);
	PRAGMA user_version=6;`)
	return err
}

type SyncConfiguration struct {
	providers           []byte
	local, peer, common string
	secret              []byte
	saved               map[string][]byte
}

func (c SyncConfiguration) fingerprint(id, value string) []byte {
	input, _ := json.Marshal([]string{"hreader sync config v1", c.local, c.peer, c.common, id, value})
	mac := hmac.New(sha256.New, c.secret)
	_, _ = mac.Write(input)
	return mac.Sum(nil)
}

func (c SyncConfiguration) Providers() []byte { return c.providers }

func (c SyncConfiguration) Matches(values map[string]string) map[string]bool {
	out := make(map[string]bool, len(c.saved))
	for id, previous := range c.saved {
		current, ok := values[id]
		out[id] = ok && hmac.Equal(previous, c.fingerprint(id, current))
	}
	return out
}

// ReadSyncConfiguration holds the profile connection only while reading the
// expected configuration files and private comparison tags. Tags never leave
// the originating profile. Peers exchange evidence of equality with a check.
func ReadSyncConfiguration(ctx context.Context, local, peer, common, expectedVersion string) (SyncConfiguration, error) {
	if local == "" || peer == "" || common == "" || local == peer {
		return SyncConfiguration{}, ErrSyncBaselineUnavailable
	}
	store, err := Current()
	if err != nil {
		return SyncConfiguration{}, err
	}
	conn, err := store.db.Conn(ctx)
	if err != nil {
		return SyncConfiguration{}, err
	}
	defer conn.Close()
	version, files, secret, err := readProfileVersion(ctx, store, conn)
	if err != nil {
		return SyncConfiguration{}, err
	}
	if version.String() != expectedVersion {
		return SyncConfiguration{}, ErrPreviewStale
	}
	var matched string
	err = conn.QueryRowContext(ctx, `SELECT common FROM sync_relationships
		WHERE local_id=? AND peer_id=? AND scope=? AND local_epoch=? AND common=?`,
		local, peer, FullSyncScope, version.Epoch, common).Scan(&matched)
	if errors.Is(err, sql.ErrNoRows) {
		return SyncConfiguration{}, ErrSyncBaselineUnavailable
	}
	if err != nil {
		return SyncConfiguration{}, err
	}
	rows, err := conn.QueryContext(ctx, "SELECT record_id,fingerprint FROM sync_configuration WHERE local_id=? AND peer_id=?", local, peer)
	if err != nil {
		return SyncConfiguration{}, err
	}
	defer rows.Close()
	out := SyncConfiguration{providers: files["data/providers.json"], local: local, peer: peer, common: common, secret: secret, saved: map[string][]byte{}}
	for rows.Next() {
		var id string
		var tag []byte
		if err := rows.Scan(&id, &tag); err != nil {
			return SyncConfiguration{}, err
		}
		out.saved[id] = tag
	}
	return out, rows.Err()
}

// setSyncConfiguration is used within a future confirmed-batch transaction.
// Each profile records its own committed canonical values for the same common
// revision, and may omit entries that still require a user's Key choice.
func setSyncConfiguration(tx *sql.Tx, local, peer, common string, values map[string]string) error {
	var secret []byte
	err := tx.QueryRow(`SELECT config_secret FROM sync_profile p JOIN sync_relationships r ON r.local_epoch=p.epoch
		WHERE r.local_id=? AND r.peer_id=? AND r.common=?`, local, peer, common).Scan(&secret)
	if err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM sync_configuration WHERE local_id=? AND peer_id=?", local, peer); err != nil {
		return err
	}
	config := SyncConfiguration{local: local, peer: peer, common: common, secret: secret}
	for id, value := range values {
		if _, err := tx.Exec("INSERT INTO sync_configuration VALUES(?,?,?,?)", local, peer, id, config.fingerprint(id, value)); err != nil {
			return err
		}
	}
	return nil
}
