package database

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
)

// TrackSettings reconciles one complete namespace of portable settings.
// Only fingerprints enter SQLite. Reconciliation on load also repairs the
// gap if the application quit after publishing JSON but before SQLite commit.
func TrackSettings(group string, entries map[string]any, publish func() error) error {
	return trackSettings(group, func() (map[string]any, error) { return entries, nil }, publish)
}

func UpdatePrompts(load func() (map[string]any, error), publish func() error) error {
	return trackSettings("prompts", load, publish)
}

func trackSettings(group string, load func() (map[string]any, error), publish func() error) error {
	if group != "api" && group != "preferences" && group != "prompts" {
		return errors.New("未知配置类别")
	}
	return runBusiness(func(_ *Store, tx *sql.Tx) error {
		entries, err := load()
		if err != nil {
			return err
		}
		prefix := group + ":"
		rows, err := tx.Query("SELECT id FROM settings WHERE substr(id,1,?)=?", len(prefix), prefix)
		if err != nil {
			return err
		}
		defer rows.Close()
		stale := map[string]bool{}
		for rows.Next() {
			var id string
			if err = rows.Scan(&id); err != nil {
				return err
			}
			stale[id] = true
		}
		if err = rows.Err(); err != nil {
			return err
		}
		for key, value := range entries {
			id := prefix + key
			existing := stale[id]
			delete(stale, id)
			b, err := json.Marshal(value)
			if err != nil {
				return err
			}
			digest := sha256.Sum256(b)
			if _, err = tx.Exec(`INSERT INTO settings VALUES(?,?) ON CONFLICT(id) DO UPDATE SET digest=excluded.digest WHERE digest<>excluded.digest`, id, digest[:]); err != nil {
				return err
			}
			if publish == nil && !existing {
				if _, err = tx.Exec("UPDATE change_log SET changed_ms=0 WHERE entity='settings' AND record_id=? AND revision=1 AND operation='insert'", id); err != nil {
					return err
				}
			}
		}
		for id := range stale {
			if _, err = tx.Exec("DELETE FROM settings WHERE id=?", id); err != nil {
				return err
			}
		}
		if publish != nil {
			return publish()
		}
		return nil
	})
}
