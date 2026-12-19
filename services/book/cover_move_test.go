package book

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCoverIndexTransfer(t *testing.T) {
	root := filepath.Join(isolateLibrarySettings(t), "books")
	nested := filepath.Join(root, "分组_%", "child")
	target := filepath.Join(root, "target")
	for _, d := range []string{nested, target} {
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	a := new(BookService)
	lib, err := a.AddLibrary("folder", root)
	if err != nil {
		t.Fatal(err)
	}
	db, err := a.cache.open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	src := filepath.Join(nested, "sample.pdf")
	if err = os.WriteFile(src, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	v := currentVersion(src)
	const jpeg = "/9j/AA=="
	if err = a.StoreCover(src, v, jpeg); err != nil {
		t.Fatal(err)
	}
	if err = a.ChangePDF(lib.ID, src, v, "copy", target); err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(target, "sample.pdf")
	if a.CachedCover(src, v) != jpeg || a.CachedCover(copied, currentVersion(copied)) != jpeg {
		t.Fatal("copy must share the original cover")
	}
	for _, op := range [][3]string{{"分组_%", "rename", "新组"}, {"新组", "move", "target"}} {
		info, err := os.Stat(filepath.Join(root, op[0]))
		if err != nil {
			t.Fatal(err)
		}
		if err = a.ChangeFolder(lib.ID, op[0], fileVersion(info), op[1], op[2]); err != nil {
			t.Fatal(err)
		}
	}
	moved := filepath.Join(target, "新组", "child", "sample.pdf")
	if a.CachedCover(moved, v) != jpeg || a.CachedCover(src, v) != "" {
		t.Fatal("nested cover index did not follow folder")
	}
	if err = os.WriteFile(moved, []byte("replacement content"), 0600); err != nil {
		t.Fatal(err)
	}
	changed := currentVersion(moved)
	dest := filepath.Join(filepath.Dir(moved), "new.pdf")
	if _, err = db.Exec("INSERT INTO files(path,version,hash) SELECT ?,?,hash FROM files WHERE path=?", dest, changed, moved); err != nil {
		t.Fatal(err)
	}
	if err = a.ChangePDF(lib.ID, moved, changed, "rename", "new"); err != nil {
		t.Fatal(err)
	}
	if a.CachedCover(dest, changed) != "" || a.CachedCover(moved, v) != "" {
		t.Fatal("stale mapping after path reuse")
	}
	if a.CachedCover(copied, currentVersion(copied)) != jpeg {
		t.Fatal("unrelated cover removed")
	}
}
