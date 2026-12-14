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
	saved               map[string]syncConfigurationTag
}

type syncConfigurationTag struct {
	digest   []byte
	revision string
}

func (c SyncConfiguration) fingerprint(id, value string) []byte {
	return c.fingerprintAt(id, value, c.common)
}

func (c SyncConfiguration) fingerprintAt(id, value, revision string) []byte {
	input, _ := json.Marshal([]string{"hreader sync config v1", c.local, c.peer, revision, id, value})
	mac := hmac.New(sha256.New, c.secret)
	_, _ = mac.Write(input)
	return mac.Sum(nil)
}

func (c SyncConfiguration) Providers() []byte { return c.providers }

func (c SyncConfiguration) Matches(values map[string]string) map[string]bool {
	out := make(map[string]bool, len(c.saved))
	for id, previous := range c.saved {
		current, ok := values[id]
		out[id] = ok && hmac.Equal(previous.digest, c.fingerprintAt(id, current, previous.revision))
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
	saved, err := readSyncConfigurationTags(ctx, conn, local, peer)
	if err != nil {
		return SyncConfiguration{}, err
	}
	return SyncConfiguration{providers: files["data/providers.json"], local: local, peer: peer, common: common, secret: secret, saved: saved}, nil
}

type syncConfigQuery interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func readSyncConfigurationTags(ctx context.Context, q syncConfigQuery, local, peer string) (map[string]syncConfigurationTag, error) {
	rows, err := q.QueryContext(ctx, `SELECT c.record_id,c.fingerprint,coalesce(nullif(c.revision,''),r.common)
	 FROM sync_configuration c JOIN sync_relationships r USING(local_id,peer_id)
	 WHERE c.local_id=? AND c.peer_id=?`, local, peer)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]syncConfigurationTag{}
	for rows.Next() {
		var id string
		var tag syncConfigurationTag
		if err := rows.Scan(&id, &tag.digest, &tag.revision); err != nil {
			return nil, err
		}
		out[id] = tag
	}
	return out, rows.Err()
}

// setSyncConfiguration is used within a future confirmed-batch transaction.
// Each profile records its own committed canonical values for the same common
// revision, and may omit entries that still require a user's Key choice.
func setSyncConfiguration(tx *sql.Tx, local, peer, common string, values map[string]string, retained ...map[string]syncConfigurationTag) error {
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
		if _, err := tx.Exec("INSERT INTO sync_configuration VALUES(?,?,?,?,?)", local, peer, id, config.fingerprint(id, value), common); err != nil {
			return err
		}
	}
	for _, tags := range retained {
		for id, tag := range tags {
			if _, err := tx.Exec("INSERT INTO sync_configuration VALUES(?,?,?,?,?)", local, peer, id, tag.digest, tag.revision); err != nil {
				return err
			}
		}
	}
	return nil
}
