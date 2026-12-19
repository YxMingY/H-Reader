package book

import (
	"os"
	"path/filepath"
	"testing"
)

func TestShelfDragProtectionAndCopy(t *testing.T) {
	home := isolateLibrarySettings(t)
	root := filepath.Join(home, "books")
	dest := filepath.Join(root, "dest")
	z := filepath.Join(root, "Zotero")
	storage := filepath.Join(z, "storage", "ABCD1234")
	for _, d := range []string{dest, storage} {
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	src := filepath.Join(root, "源.pdf")
	attachment := filepath.Join(storage, "paper.pdf")
	outside := filepath.Join(home, "outside.pdf")
	for _, p := range []string{src, attachment, outside, filepath.Join(z, "zotero.sqlite")} {
		if err := os.WriteFile(p, []byte("sample"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	a := new(BookService)
	entry, err := a.AddLibrary("folder", root)
	if err != nil {
		t.Fatal(err)
	}
	listing, err := a.ScanShelf(root)
	if err != nil || len(listing.Books) != 2 {
		t.Fatal(listing, err)
	}
	for _, b := range listing.Books {
		if b.Protected != (b.Path == attachment) {
			t.Fatal(b)
		}
	}
	paths, err := dragPaths(root, listing.Books)
	if err != nil || len(paths) != 2 {
		t.Fatal(paths, err)
	}
	for _, p := range []string{outside, src} {
		if _, err := dragPaths(root, []BookInfo{{Path: p, Version: currentVersion(outside) + "old"}}); err == nil {
			t.Fatal(p)
		}
	}
	if err = a.ChangePDF(entry.ID, src, currentVersion(src), "copy", dest); err != nil {
		t.Fatal(err)
	}
	if err = a.ChangePDF(entry.ID, src, currentVersion(src), "copy", dest); err == nil {
		t.Fatal("overwrote existing file")
	}
	if err = a.ChangePDF(entry.ID, attachment, currentVersion(attachment), "move", dest); err == nil {
		t.Fatal("moved managed file")
	}
	for _, p := range []string{src, attachment, filepath.Join(dest, filepath.Base(src))} {
		if data, e := os.ReadFile(p); e != nil || string(data) != "sample" {
			t.Fatal(p, e)
		}
	}
}
