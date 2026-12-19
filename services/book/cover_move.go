package book

import (
	"database/sql"
	"os"
	"path/filepath"
)

// Only change the path index after a successful filesystem operation. A cache
// failure must not turn a completed move into an apparent filesystem failure.
func (c *shelfCache) updateIndex(change func(*sql.Tx) error) {
	c.hashMu.Lock()
	defer c.hashMu.Unlock()
	db, err := c.open()
	if err != nil {
		return
	}
	tx, err := db.Begin()
	if err != nil {
		return
	}
	defer tx.Rollback()
	if change(tx) == nil {
		_ = tx.Commit()
	}
}

func (c *shelfCache) transferPDF(src, dest string, original os.FileInfo, keepSource bool) {
	c.updateIndex(func(tx *sql.Tx) error {
		// The destination name may have belonged to another PDF, even one
		// with the same size and mtime. Discard any old mapping on a miss.
		if _, err := tx.Exec("DELETE FROM files WHERE path=?", dest); err != nil {
			return err
		}
		version := fileVersion(original)
		if keepSource {
			now, err := os.Lstat(src)
			if err != nil || !os.SameFile(now, original) || fileVersion(now) != version {
				return nil
			}
		}
		if saved, err := os.Lstat(dest); err == nil && saved.Mode().IsRegular() && saved.Size() == original.Size() {
			// A copy (including cross-volume moves) can have a new mtime.
			if _, err := tx.Exec(`INSERT INTO files(path,version,hash)
				SELECT ?,?,hash FROM files WHERE path=? AND version=?`, dest, fileVersion(saved), src, version); err != nil {
				return err
			}
		}
		if !keepSource {
			_, err := tx.Exec("DELETE FROM files WHERE path=?", src)
			return err
		}
		return nil
	})
}

func (c *shelfCache) transferFolder(src, dest string) {
	c.updateIndex(func(tx *sql.Tx) error {
		// Match literal directory boundaries, including names with % or _.
		from, to := src+string(filepath.Separator), dest+string(filepath.Separator)
		if _, err := tx.Exec("DELETE FROM files WHERE substr(path,1,length(?))=?", to, to); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE files SET path=? || substr(path,length(?)+1)
			WHERE substr(path,1,length(?))=?`, to, from, from, from)
		return err
	})
}
