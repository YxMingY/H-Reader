package book

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestShelfCacheAndFileChanges(t *testing.T) {
	home := isolateLibrarySettings(t)
	dir := filepath.Join(home, "books")
	target := filepath.Join(dir, "sub")
	if err := os.MkdirAll(target, 0700); err != nil {
		t.Fatal(err)
	}
	a := &BookService{}
	lib, err := a.AddLibrary("folder", dir)
	if err != nil {
		t.Fatal(err)
	}
	const jpeg = "/9j/AA=="
	paths := make([]string, 110)
	for i := range paths {
		path := filepath.Join(dir, fmt.Sprintf("%d.pdf", i))
		paths[i] = path
		if err := os.WriteFile(path, []byte(fmt.Sprint(i)), 0600); err != nil {
			t.Fatal(err)
		}
		if err := a.StoreCover(path, currentVersion(path), jpeg); err != nil {
			t.Fatal(err)
		}
	}
	a.cache.db.Close()
	b := &BookService{}
	defer func() {
		if b.cache.db != nil {
			b.cache.db.Close()
		}
	}()
	start := time.Now()
	for _, path := range paths {
		if b.CachedCover(path, currentVersion(path)) != jpeg {
			t.Fatalf("cold cache after restart %s", path)
		}
	}
	t.Logf("110 warm thumbnail lookups %v", time.Since(start))
	path := paths[0]
	v := currentVersion(path)
	for _, name := range []string{"1.pdf", "../escape", "bad/name"} {
		if b.ChangePDF(lib.ID, path, v, "rename", name) == nil {
			t.Fatal("unsafe rename", name)
		}
	}
	if err := b.ChangePDF(lib.ID, path, v, "rename", "updated"); err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(dir, "updated.pdf")
	if err := b.ChangePDF(lib.ID, path, v, "move", target); err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(target, "updated.pdf")
	if b.CachedCover(path, v) != jpeg {
		t.Fatal("cover lost on move")
	}
	if err := os.WriteFile(path, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if b.CachedCover(path, currentVersion(path)) != "" || b.ChangePDF(lib.ID, path, v, "rename", "old") == nil {
		t.Fatal("stale snapshot accepted")
	}
	if err := os.WriteFile(filepath.Join(target, "zotero.sqlite"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if b.ChangePDF(lib.ID, path, currentVersion(path), "rename", "forbidden") == nil || b.ChangePDF(lib.ID, paths[1], currentVersion(paths[1]), "move", target) == nil {
		t.Fatal("Zotero not protected")
	}
	if err := b.ClearCoverCache(); err != nil {
		t.Fatal(err)
	}
	if n, err := b.CoverCacheSize(); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestShelfWatch(t *testing.T) {
	root := t.TempDir()
	a := &BookService{}
	rev := a.LibraryRevision(root)
	defer a.LibraryRevision("")
	for i := 0; i < 80; i++ {
		if err := os.WriteFile(filepath.Join(root, "new.pdf"), []byte{byte(i)}, 0600); err != nil {
			t.Fatal(err)
		}
		time.Sleep(25 * time.Millisecond)
		if a.LibraryRevision(root) != rev {
			return
		}
	}
	t.Fatal("did not observe PDF")
}

func TestFolderManagement(t *testing.T) {
	home := isolateLibrarySettings(t)
	a := &BookService{}
	defer func() {
		if a.cache.db != nil {
			a.cache.db.Close()
		}
	}()
	root := filepath.Join(home, "books")
	other := filepath.Join(home, "other")
	for _, dir := range []string{root, other} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	lib, err := a.AddLibrary("folder", root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.AddLibrary("folder", other); err != nil {
		t.Fatal(err)
	}
	change := func(src, action, name string) error {
		info, err := os.Stat(filepath.Join(root, src))
		if err != nil {
			return err
		}
		return a.ChangeFolder(lib.ID, src, fileVersion(info), action, name)
	}
	for _, args := range [][3]string{{"", "create", "A"}, {"", "create", "B"}, {"A", "create", "Child"}} {
		if err := change(args[0], args[1], args[2]); err != nil {
			t.Fatal(err)
		}
	}
	result, err := a.ScanShelf(root)
	if err != nil || len(result.Directories) != 3 || result.Directories[0].Empty || !result.Directories[1].Empty {
		t.Fatalf("directories %+v %v", result, err)
	}
	for _, args := range [][3]string{{"", "create", "../outside"}, {"A", "rename", "B"}, {"A", "move", "A/Child"}, {"A", "move", "../other"}, {"A", "trash", ""}, {"", "rename", "oops"}, {"", "trash", ""}} {
		if change(args[0], args[1], args[2]) == nil {
			t.Fatalf("accepted %+v", args)
		}
	}
	file := filepath.Join(root, "A", "paper.pdf")
	if err = os.WriteFile(file, []byte("paper"), 0600); err != nil {
		t.Fatal(err)
	}
	if a.ChangePDF(lib.ID, file, currentVersion(file), "move", other) == nil {
		t.Fatal("cross-library move")
	}
	link := filepath.Join(root, "alias")
	if os.Symlink(other, link) == nil {
		if a.ChangePDF(lib.ID, file, currentVersion(file), "move", link) == nil || change("alias", "create", "escape") == nil {
			t.Fatal("escaped via alias")
		}
	}
	if err = change("A", "rename", "New"); err != nil {
		t.Fatal(err)
	}
	if err = change("New", "move", "B"); err != nil {
		t.Fatal(err)
	}
	if err = change("B/New", "move", ""); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(root, "New", "paper.pdf")); err != nil {
		t.Fatal(err)
	}
}
