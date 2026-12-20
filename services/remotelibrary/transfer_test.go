package remotelibrary

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"hreader/services/config"
)

type loopback struct {
	s                  Server
	e                  config.LibraryEntry
	interrupt, corrupt bool
	offsets            []int64
}

func (l *loopback) Call(ctx context.Context, method string, in, out any) error {
	r := in.(Request)
	if method == "library.block" {
		l.offsets = append(l.offsets, r.Offset)
		if l.interrupt && r.Offset > 0 {
			return context.Canceled
		}
	}
	result, err := l.s.serve(ctx, l.e, r, method)
	if err != nil {
		return err
	}
	if l.corrupt && method == "library.block" {
		result.([]byte)[7] ^= 1
	}
	body, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return json.Unmarshal(body, out)
}
func TestDownloadResumeAndSave(t *testing.T) {
	home := t.TempDir()
	for _, k := range []string{"HOME", "APPDATA", "XDG_CONFIG_HOME"} {
		t.Setenv(k, home)
	}
	ctx := t.Context()
	l := loopback{e: config.LibraryEntry{Kind: "folder", ID: "qa", Path: t.TempDir()}, interrupt: true}
	file := filepath.Join(l.e.Path, "book.pdf")
	content := append([]byte("%PDF-1.4"), bytes.Repeat([]byte("a"), block*2)...)
	if err := os.WriteFile(file, content, 0600); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(home, "private.pdf")
	os.WriteFile(other, content, 0600)
	os.Symlink(other, filepath.Join(l.e.Path, "link.pdf"))
	var cat Catalog
	if err := l.Call(ctx, "library.catalog", Request{}, &cat); err != nil || len(cat.Files) != 1 {
		t.Fatal(err, cat)
	}
	raw, _ := json.Marshal(cat)
	if bytes.Contains(raw, []byte(l.e.Path)) {
		t.Fatal("absolute path exposed")
	}
	var c Client
	if _, err := c.Fetch(ctx, &l, Request{ID: other}, nil); !errors.Is(err, stale) {
		t.Fatal("accepted unknown ID")
	}
	r := Request{ID: cat.Files[0].ID}
	if _, err := c.Fetch(ctx, &l, r, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	l.interrupt = false
	l.offsets = nil
	path, err := c.Fetch(ctx, &l, r, nil)
	if err != nil || l.offsets[0] != block || digest(path) != digest(file) {
		t.Fatal(err, l.offsets)
	}
	dir := t.TempDir()
	for _, rel := range []string{"../book.pdf", "dir/../../book.pdf", "/book.pdf", "invalid.txt", "a\\b.pdf"} {
		if _, err = Save(path, dir, rel); err == nil {
			t.Fatal(rel)
		}
	}
	if err = os.Symlink(home, filepath.Join(dir, "link")); err == nil {
		if _, err = Save(path, dir, "link/file.pdf"); err == nil {
			t.Fatal("link")
		}
	}
	dest, err := Save(path, dir, "section/book.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if again, err := Save(path, dir, "section/book.pdf"); err != nil || dest != again {
		t.Fatal(again, err)
	}
	if err = os.WriteFile(dest, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	if next, err := Save(path, dir, "section/book.pdf"); err != nil || next == dest || digest(next) != digest(file) {
		t.Fatal(next, err)
	}
	os.Remove(path)
	l.corrupt = true
	if _, err = c.Fetch(ctx, &l, r, nil); err == nil {
		t.Fatal("accepted corrupted file")
	}
	if _, err = os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("corrupted file published")
	}
	os.WriteFile(file, []byte("%PDF-1.4"), 0600)
	if _, err = c.Fetch(ctx, &l, r, nil); !errors.Is(err, stale) {
		t.Fatal("stale snapshot accepted")
	}
}
