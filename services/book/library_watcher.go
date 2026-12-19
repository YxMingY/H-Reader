package book

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/fsnotify/fsnotify"
)

type libraryWatcher struct {
	mu       sync.Mutex
	root     string
	watcher  *fsnotify.Watcher
	revision atomic.Uint64
}

// One watcher for the active shelf. The UI also reconciles periodically for
// network volumes, missed events and platforms with low descriptor limits.
func (a *BookService) LibraryRevision(root string) uint64 {
	c := &a.changes
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.root == root {
		return c.revision.Load()
	}
	if c.watcher != nil {
		c.watcher.Close()
		c.watcher = nil
	}
	c.root = root
	rev := c.revision.Add(1)
	if root != "" {
		if w, err := fsnotify.NewWatcher(); err == nil {
			c.watcher = w
			go c.listen(w)
			go watchTree(w, root)
		}
	}
	return rev
}

func (c *libraryWatcher) listen(w *fsnotify.Watcher) {
	for {
		select {
		case e, ok := <-w.Events:
			if !ok {
				return
			}
			name := filepath.Base(e.Name)
			if e.Has(fsnotify.Create) {
				if info, err := os.Lstat(e.Name); err == nil && info.IsDir() {
					go watchTree(w, e.Name)
				}
			}
			// Ignore SQLite shared-memory churn caused by our own read transactions.
			if name == "zotero.sqlite-shm" {
				continue
			}
			if strings.EqualFold(filepath.Ext(name), ".pdf") || name == "zotero.sqlite" || name == "zotero.sqlite-wal" || e.Has(fsnotify.Rename|fsnotify.Remove|fsnotify.Create) {
				c.revision.Add(1)
			}
		case _, ok := <-w.Errors:
			if !ok {
				return
			}
			c.revision.Add(1)
		}
	}
}

func watchTree(w *fsnotify.Watcher, root string) {
	count := 0
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if count >= 1024 || w.Add(path) != nil {
				return filepath.SkipAll
			}
			count++
		}
		return nil
	})
}
