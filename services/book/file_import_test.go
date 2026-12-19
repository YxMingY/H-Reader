package book

import (
	"os"
	"path/filepath"
	"testing"
)

func TestImportToCurrentShelf(t *testing.T) {
	home := isolateLibrarySettings(t)
	root := filepath.Join(home, "books")
	dir := filepath.Join(root, "sub")
	z := filepath.Join(root, "Zotero")
	for _, d := range []string{dir, z} {
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(z, "zotero.sqlite"), "")
	src := filepath.Join(home, "测试.PDF")
	existing := filepath.Join(dir, filepath.Base(src))
	bad := filepath.Join(home, "fake.pdf")
	write(src, "%PDF-1.7 source")
	write(existing, "%PDF-1.7 original")
	write(bad, "not a pdf")
	a := new(BookService)
	entry, err := a.AddLibrary("folder", root)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.RememberLibrary(entry.ID); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"Zotero", "../", "/"} {
		if _, err = a.ImportPDFs(entry.ID, "", target, []string{src}); err == nil {
			t.Fatal(target)
		}
	}
	if _, err = a.ImportPDFs("other", "", "", []string{src}); err == nil {
		t.Fatal("wrong library")
	}
	result, err := a.ImportPDFs(entry.ID, "", "sub", []string{src, existing, bad, "notes.txt", src})
	if err != nil || result.Done != 2 || result.Skipped != 3 || result.Undo == "" {
		t.Fatal(result, err)
	}
	for _, path := range []string{src, filepath.Join(dir, "测试 (2).PDF"), filepath.Join(dir, "测试 (3).PDF")} {
		b, err := os.ReadFile(path)
		if err != nil || string(b) != "%PDF-1.7 source" {
			t.Fatal(path, err)
		}
		write(path, "changed")
	}
	if b, _ := os.ReadFile(existing); string(b) != "%PDF-1.7 original" {
		t.Fatal("overwrote destination")
	}
	if n, err := a.UndoImport(entry.ID, result.Undo); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if _, err := a.UndoImport(entry.ID, result.Undo); err == nil {
		t.Fatal("reused ticket")
	}
}
