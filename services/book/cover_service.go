package book

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image/jpeg"
	"path/filepath"
	"strings"
	"sync"
)

const coverWorkers = 2

type coverKey struct{ path, version string }
type coverJob struct {
	done    chan struct{}
	result  string
	aborted bool
}
type coverQueue struct {
	mu    sync.Mutex
	jobs  map[coverKey]*coverJob
	slots chan struct{}
}

// A caller waiting on another request can leave without cancelling its render.
// Use the call goroutines as workers so an idle bookshelf needs no goroutines.
func (q *coverQueue) run(ctx context.Context, key coverKey, work func() string) string {
	q.mu.Lock()
	if q.jobs == nil {
		q.jobs = make(map[coverKey]*coverJob)
		q.slots = make(chan struct{}, coverWorkers)
	}
	if job := q.jobs[key]; job != nil {
		q.mu.Unlock()
		select {
		case <-ctx.Done():
			return ""
		case <-job.done:
			if job.aborted && ctx.Err() == nil {
				return q.run(ctx, key, work)
			}
			return job.result
		}
	}
	job := &coverJob{done: make(chan struct{})}
	job.aborted = true
	q.jobs[key] = job
	q.mu.Unlock()
	defer func() { q.mu.Lock(); delete(q.jobs, key); close(job.done); q.mu.Unlock() }()
	select {
	case <-ctx.Done():
		return ""
	case q.slots <- struct{}{}:
	}
	defer func() { <-q.slots }()
	if ctx.Err() == nil {
		job.result = work()
		job.aborted = false
	}
	return job.result
}

// ShelfCover returns a bare JPEG base64 string. Only an empty success asks the
// caller to use PDF.js. Stale snapshots must never trigger a full PDF transfer.
func (a *BookService) ShelfCover(ctx context.Context, path, version string) (string, error) {
	return a.shelfCover(ctx, path, version, renderNativeCover)
}

var errStaleCover = errors.New("封面已过期")

func (a *BookService) shelfCover(ctx context.Context, path, version string, render func(string) ([]byte, error)) (string, error) {
	if version == "" || !filepath.IsAbs(path) || !strings.EqualFold(filepath.Ext(path), ".pdf") {
		return "", errStaleCover
	}
	path = cachePath(path)
	if currentVersion(path) != version {
		return "", errStaleCover
	}
	// Warm reads bypass the render queue, including while large files are hashing.
	if data := a.cachedJPEG(path, version); validCoverHeader(data) {
		return base64.StdEncoding.EncodeToString(data), nil
	}
	result := a.cache.queue.run(ctx, coverKey{path, version}, func() string {
		if currentVersion(path) != version {
			return ""
		}
		// On an unindexed path the content may already have a cover under another name.
		hash, err := a.shelfHash(path)
		if currentVersion(path) != version {
			return ""
		}
		db, dbErr := a.cache.open()
		persist := err == nil && dbErr == nil
		if persist {
			var data []byte
			if db.QueryRow("SELECT jpeg FROM covers WHERE hash=?", hash).Scan(&data) == nil && validCoverHeader(data) {
				return base64.StdEncoding.EncodeToString(data)
			}
		}
		data, err := render(path)
		if err != nil || !validCoverHeader(data) || currentVersion(path) != version {
			return ""
		}
		if persist {
			_, _ = db.Exec("INSERT OR REPLACE INTO covers VALUES(?,?)", hash, data)
		}
		return base64.StdEncoding.EncodeToString(data)
	})
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if currentVersion(path) != version {
		return "", errStaleCover
	}
	return result, nil
}

// Check dimensions before sending a cached blob to the WebView. The final
// decode stays in the browser, which can also detect corrupt JPEG scan data.
func validCoverHeader(data []byte) bool {
	if len(data) < 4 || len(data) > 768*1024 || !bytes.HasSuffix(data, []byte{0xff, 0xd9}) {
		return false
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	return err == nil && cfg.Width > 0 && cfg.Height > 0 && cfg.Width <= 260 && cfg.Height <= 280
}
