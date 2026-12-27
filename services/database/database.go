// Package database owns the V2 business data. The process opens one profile
// before registering Wails services and closes it after the event loop exits.
package database

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sync"

	_ "modernc.org/sqlite"
)

type Store struct {
	reading readingView // accessed only while holding the single profile connection
	db      *sql.DB
	dir     string
}

var active struct {
	sync.Mutex
	store *Store
}

func Current() (*Store, error) {
	active.Lock()
	defer active.Unlock()
	if active.store == nil {
		return nil, errors.New("阅读数据库尚未初始化")
	}
	return active.store, nil
}

func Close() error {
	active.Lock()
	defer active.Unlock()
	if active.store == nil {
		return nil
	}
	err := active.store.db.Close()
	active.store = nil
	return err
}

func connect(path string) (*sql.DB, error) {
	p := filepath.ToSlash(path)
	if !filepath.IsAbs(path) {
		return nil, errors.New("数据库路径必须为绝对路径")
	}
	if p[0] != '/' {
		p = "/" + p
	}
	u := url.URL{Scheme: "file", Path: p, RawQuery: "mode=rw&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	// Serialize local writers. Each compound read also uses one transaction.
	db.SetMaxOpenConns(1)
	return db, nil
}

func Open(root string, upgrade bool) error {
	return OpenWithProgress(root, upgrade, nil)
}

func OpenWithProgress(root string, upgrade bool, report Reporter) error {
	active.Lock()
	defer active.Unlock()
	dir := filepath.Join(root, "data")
	path := filepath.Join(dir, "hreader.db")
	if active.store != nil {
		if active.store.dir == dir && !upgrade {
			return nil
		}
		if err := active.store.db.Close(); err != nil {
			return err
		}
		active.store = nil
	}
	if upgrade {
		if err := migrateWithProgress(dir, report); err != nil {
			return fmt.Errorf("迁移到 SQLite 失败: %w", err)
		}
	}
	db, err := connect(path)
	if err != nil {
		return err
	}
	var v int
	if err = db.QueryRow("PRAGMA user_version").Scan(&v); err == nil {
		if v < 2 || v > 10 {
			err = fmt.Errorf("不支持的数据库版本 %d", v)
		} else if v < 10 {
			upgrades := []func(*sql.Tx) error{upgradeExchange, upgradeSync, upgradeSyncRoutes, upgradeSyncConfig, upgradeManualSync, upgradeSyncDefault, upgradeSyncPendingConfig, upgradeTreeSchema}
			err = transaction(db, func(tx *sql.Tx) error {
				for _, upgrade := range upgrades[v-2:] {
					if err := upgrade(tx); err != nil {
						return err
					}
				}
				return nil
			})
		}
	}
	if err == nil {
		_, err = db.Exec("CREATE TABLE IF NOT EXISTS reading_viewports(book_hash TEXT PRIMARY KEY,page INTEGER NOT NULL,viewport TEXT NOT NULL)")
	}
	if err == nil {
		var device string
		err = db.QueryRow("SELECT id FROM devices WHERE local=1").Scan(&device)
	}
	if err == nil {
		var mode string
		if err = db.QueryRow("PRAGMA journal_mode=WAL").Scan(&mode); err == nil && mode != "wal" {
			err = fmt.Errorf("无法启用 WAL (%s)", mode)
		}
	}
	if err != nil {
		db.Close()
		return fmt.Errorf("%s: %w", path, err)
	}
	if err = recoverImport(db, dir); err != nil {
		db.Close()
		return fmt.Errorf("恢复导入配置失败: %w", err)
	}
	if err = removeUnreferencedSyncStages(db, dir); err != nil {
		db.Close()
		return fmt.Errorf("读取同步暂存失败: %w", err)
	}
	active.store = &Store{db: db, dir: dir}
	return nil
}

func transaction(db *sql.DB, fn func(*sql.Tx) error) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// Run one operation against the initialized profile.
func run(fn func(*Store, *sql.Tx) error) error {
	s, err := Current()
	if err != nil {
		return err
	}
	return transaction(s.db, func(tx *sql.Tx) error { return fn(s, tx) })
}

func missing(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return os.ErrNotExist
	}
	return err
}
