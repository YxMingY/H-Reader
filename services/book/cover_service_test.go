package book

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestShelfCoverLifecycle(t *testing.T) {
	root := isolateLibrarySettings(t)
	p := filepath.Join(root, "test.pdf")
	write := func(s string) {
		if err := os.WriteFile(p, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("sample")
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, 3, 4)), nil); err != nil {
		t.Fatal(err)
	}
	v := currentVersion(p)
	ctx := context.Background()
	a := new(BookService)
	db, err := a.cache.open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	calls := 0
	render := func(string) ([]byte, error) { calls++; return buf.Bytes(), nil }
	if got, err := a.shelfCover(ctx, p, v, func(string) ([]byte, error) { return nil, os.ErrInvalid }); got != "" || err != nil {
		t.Fatal("missing fallback", err)
	}
	first, err := a.shelfCover(ctx, p, v, render)
	if err != nil || first == "" {
		t.Fatal("generation failed", err)
	}
	dst := filepath.Join(root, "renamed.pdf")
	if err := os.Rename(p, dst); err != nil {
		t.Fatal(err)
	}
	p = dst
	if got, err := a.shelfCover(ctx, p, currentVersion(p), render); got != first || err != nil || calls != 1 {
		t.Fatal("reuse failed", err)
	}
	if _, err := db.Exec("UPDATE covers SET jpeg=x'00'"); err != nil {
		t.Fatal(err)
	}
	if got, err := a.shelfCover(ctx, p, currentVersion(p), render); got != first || err != nil || calls != 2 {
		t.Fatal("repair failed", err)
	}
	write("changed")
	if _, err := a.shelfCover(ctx, p, v, render); err != errStaleCover {
		t.Fatal(err)
	}
	if _, err := a.shelfCover(ctx, p, currentVersion(p), func(string) ([]byte, error) { write("changed again"); return buf.Bytes(), nil }); err != errStaleCover {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM covers").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}
func TestCoverQueueLimit(t *testing.T) {
	var q coverQueue
	var active atomic.Int32
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			q.run(context.Background(), coverKey{path: strconv.Itoa(i)}, func() string {
				if active.Add(1) > 2 {
					t.Error("limit exceeded")
				}
				time.Sleep(time.Millisecond)
				active.Add(-1)
				return "ok"
			})
		}()
	}
	wg.Wait()
}
