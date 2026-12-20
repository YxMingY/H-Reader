package book

import (
	"os"
	"path/filepath"
	"testing"

	"hreader/services/config"
)

func TestLibraryMigrationRetainsLegacyFolder(t *testing.T) {
	home := isolateLibrarySettings(t)
	path := filepath.Join(home, "Papers")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := config.GetConfig().SetDefaultFolder(path); err != nil {
		t.Fatal(err)
	}
	service := &BookService{}
	state, err := service.GetLibraryList()
	if err != nil || len(state.Entries) != 1 {
		t.Fatalf("migration: %+v %v", state, err)
	}
	config.InvalidateConfigCache()
	if got := config.GetConfig().ReadDefaultFolder(); got != path {
		t.Fatalf("legacy folder lost: %q", got)
	}
	second := filepath.Join(home, "Second")
	if err := os.Mkdir(second, 0700); err != nil {
		t.Fatal(err)
	}
	entry, err := service.AddLibrary("folder", second)
	if err != nil {
		t.Fatal(err)
	}
	if got := config.GetConfig().ReadDefaultFolder(); got != path {
		t.Fatalf("adding changed last open: %q", got)
	}
	if err := service.RememberLibrary(entry.ID); err != nil {
		t.Fatal(err)
	}
	config.InvalidateConfigCache()
	if got := config.GetConfig().ReadDefaultFolder(); got != second {
		t.Fatalf("switch did not update legacy folder: %q", got)
	}
	if err := service.RemoveLibrary(entry.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(second); err != nil {
		t.Fatalf("removed actual folder: %v", err)
	}
	if got := config.GetConfig().ReadDefaultFolder(); got != "" {
		t.Fatalf("removed source still in legacy field: %q", got)
	}
}

func TestExplicitFolderSourceForZoteroRemainsAvailable(t *testing.T) {
	home := isolateLibrarySettings(t)
	root := filepath.Join(home, "Zotero")
	createZoteroCandidate(t, root)
	service := &BookService{}
	entry, err := service.AddLibrary("folder", root)
	if err != nil || entry.Kind != folderSource {
		t.Fatalf("explicit folder: %+v %v", entry, err)
	}
	if _, err := service.ScanBooks(entry.Path); err != nil {
		t.Fatal(err)
	}
}

func TestLibraryFolderAlias(t *testing.T) {
	home := isolateLibrarySettings(t)
	root := t.TempDir()
	alias := filepath.Join(home, "link")
	if err := os.Symlink(root, alias); err != nil {
		t.Skip(err)
	}
	b := BookService{}
	first, err := b.AddLibrary("folder", alias)
	if err != nil {
		t.Fatal(err)
	}
	second, err := b.AddLibrary("folder", root)
	if err != nil || first.ID != second.ID {
		t.Fatal(err, first, second)
	}
}
