package book

import (
	"os"
	"path/filepath"
	"testing"
)

func TestShelfSnapshotReadBoundary(t *testing.T) {
	home := isolateLibrarySettings(t)
	root := filepath.Join(home, "test-books")
	if err := os.MkdirAll(filepath.Join(root, "s", "empty"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "s", "one.pdf")
	if err := os.WriteFile(path, []byte("inside"), 0600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(home, "outside.pdf")
	if err := os.WriteFile(outside, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	a := &BookService{}
	lib, err := a.AddLibrary("folder", root)
	if err != nil {
		t.Fatal(err)
	}
	c, err := Snapshot(a, lib.ID, "s")
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Ordered) != 1 || len(c.Folders) != 2 || c.Folders[c.Current].Count != 1 {
		t.Fatalf("unexpected listing %+v, current=%+v", c, c.Folders[c.Current])
	}
	id := c.Ordered[0].ID
	data, err := c.Read(id)
	if err != nil || string(data) != "inside" {
		t.Fatalf("%s %v", data, err)
	}
	if _, err = c.Read(outside); err == nil {
		t.Fatal("accepted path")
	}
	again, err := Snapshot(a, lib.ID, "")
	if err != nil || again.Revision != c.Revision || again.Books[id] == nil {
		t.Fatal("unstable ids")
	}
	if err = os.WriteFile(path, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Read(id); err == nil {
		t.Fatal("accepted changed file")
	}
	if err = os.Rename(path, path+".bak"); err != nil {
		t.Fatal(err)
	}
	if os.Symlink(outside, path) == nil {
		if _, err = c.Read(id); err == nil {
			t.Fatal("followed escaping symlink")
		}
	}
}

func TestShelfZoteroMembership(t *testing.T) {
	root := isolateLibrarySettings(t)
	path := filepath.Join(root, "item.pdf")
	if err := os.WriteFile(path, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "zotero.sqlite"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	a := &BookService{}
	lib, err := a.AddLibrary("zotero", root)
	if err != nil {
		t.Fatal(err)
	}
	a.chatZoteroRoot = root
	a.chatZotero = &ZoteroLibrary{Collections: []ZoteroCollection{{ID: 1, Name: "parent"}, {ID: 2, ParentID: 1, Name: "child"}}, PDFs: []ZoteroPDF{{Key: "item", Book: BookInfo{Title: "example", Path: path}, CollectionIDs: []int64{1, 2}}}}
	c, err := Snapshot(a, lib.ID, "1")
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Ordered) != 1 || len(c.Ordered[0].Groups) != 2 || c.Folders[c.Current].Count != 1 {
		t.Fatal("duplicate membership counted twice")
	}
}
