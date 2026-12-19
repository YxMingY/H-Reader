package book

import (
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"hreader/services/database"
	"hreader/services/storage"
	"os"
	"path/filepath"
	"sync"
)

// Only bookshelf previews use the stat shortcut. Reader writes and exports
// always identify PDFs from the actual contents.
type shelfCache struct {
	queue  coverQueue
	mu     sync.Mutex
	hashMu sync.Mutex
	db     *sql.DB
}

func fileVersion(info os.FileInfo) string {
	return fmt.Sprintf("%d-%d", info.Size(), info.ModTime().UnixNano())
}

func currentVersion(path string) string {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return fileVersion(info)
}

func (c *shelfCache) open() (*sql.DB, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.db != nil {
		return c.db, nil
	}
	path, err := storage.Path("cache", "index.db")
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS files(path TEXT PRIMARY KEY,version TEXT,hash TEXT);
 CREATE TABLE IF NOT EXISTS covers(hash TEXT PRIMARY KEY, jpeg BLOB)`)
	if err != nil {
		db.Close()
		return nil, err
	}
	c.db = db
	return db, nil
}

func cachePath(path string) string {
	if actual, err := filepath.EvalSymlinks(path); err == nil {
		return actual
	}
	return path
}

func (a *BookService) ShelfState(path string) (database.ReadingState, error) {
	hash, err := a.shelfHash(path)
	if err != nil {
		return database.ReadingState{}, err
	}
	return database.ReadingStateFor(hash)
}

func (a *BookService) shelfHash(path string) (string, error) {
	a.cache.hashMu.Lock()
	defer a.cache.hashMu.Unlock()
	path = cachePath(path)
	v := currentVersion(path)
	db, err := a.cache.open()
	var hash string
	if err != nil || v == "" || db.QueryRow("SELECT hash FROM files WHERE path=? AND version=?", path, v).Scan(&hash) != nil {
		hash, err = CalculateFileHash(path)
		if err != nil {
			return "", err
		}
		if db != nil && v != "" && currentVersion(path) == v {
			_, _ = db.Exec("INSERT OR REPLACE INTO files VALUES(?,?,?)", path, v, hash)
		}
	}
	return hash, nil
}

func (a *BookService) CachedCover(path, version string) string {
	return base64.StdEncoding.EncodeToString(a.cachedJPEG(cachePath(path), version))
}

func (a *BookService) cachedJPEG(path, version string) []byte {
	db, err := a.cache.open()
	var data []byte
	if err != nil || db.QueryRow("SELECT jpeg FROM files JOIN covers USING(hash) WHERE path=? AND version=?", path, version).Scan(&data) != nil {
		return nil
	}
	return data
}

func (a *BookService) StoreCover(path, version, image string) error {
	if len(image) > 1024*1024 || version == "" || currentVersion(path) != version {
		return errors.New("封面已过期")
	}
	data, err := base64.StdEncoding.DecodeString(image)
	if err != nil || len(data) < 3 || data[0] != 255 || data[1] != 216 {
		return errors.New("无效封面")
	}
	db, err := a.cache.open()
	if err != nil {
		return err
	}
	// The progress queue may still be hashing this PDF.
	hash, err := a.shelfHash(path)
	if err != nil {
		return err
	}
	if currentVersion(path) != version {
		return errors.New("文件已变化")
	}
	_, err = db.Exec("INSERT OR REPLACE INTO covers VALUES(?,?)", hash, data)
	return err
}

func (a *BookService) CoverCacheSize() (int64, error) {
	db, err := a.cache.open()
	if err != nil {
		return 0, err
	}
	var n int64
	err = db.QueryRow("SELECT COALESCE(SUM(length(jpeg)),0) FROM covers").Scan(&n)
	return n, err
}

func (a *BookService) ClearCoverCache() error {
	db, err := a.cache.open()
	if err != nil {
		return err
	}
	_, err = db.Exec("DELETE FROM covers; VACUUM")
	return err
}
