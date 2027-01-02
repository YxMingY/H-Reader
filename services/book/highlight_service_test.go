package book

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"hreader/services/config"
	"hreader/services/database"
)

func TestHighlightPersistenceByPDFContent(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("APPDATA", os.Getenv("HOME"))
	t.Setenv("XDG_CONFIG_HOME", os.Getenv("HOME"))
	t.Setenv("USERPROFILE", home)
	t.Chdir(os.Getenv("HOME"))
	if err := config.InitializeStorage(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	pdf := []byte("%PDF-1.4 test document")
	original := filepath.Join(home, "original.pdf")
	if err := os.WriteFile(original, pdf, 0600); err != nil {
		t.Fatal(err)
	}

	var service HighlightService
	rects := []HighlightRect{
		{PageNum: 1, X: 0.2, Y: 0.8, Width: 0.3, Height: 0.02},
		{PageNum: 2, X: 0.1, Y: 0.2, Width: 0.4, Height: 0.02},
	}
	saved, err := service.AddHighlight(original, rects, "sample")
	if err != nil {
		t.Fatal(err)
	}
	if saved.Text != "sample" || saved.ID == "" || saved.Color != "yellow" || saved.CreatedAt <= 0 {
		t.Fatalf("missing highlight metadata: %+v", saved)
	}
	data, err := os.ReadFile(original)
	if err != nil || string(data) != string(pdf) {
		t.Fatalf("original PDF changed: %v", err)
	}

	moved := filepath.Join(home, "renamed.pdf")
	if err := os.Rename(original, moved); err != nil {
		t.Fatal(err)
	}
	var reopened HighlightService
	got, err := reopened.GetHighlights(moved)
	if err != nil || !reflect.DeepEqual(got, []Highlight{saved}) {
		t.Fatalf("saved highlight was not restored: %+v, %v", got, err)
	}
	if err := reopened.RemoveHighlight(moved, saved.ID); err != nil {
		t.Fatal(err)
	}
	got, err = service.GetHighlights(moved)
	if err != nil || len(got) != 0 {
		t.Fatalf("removed highlight still present: %+v, %v", got, err)
	}
}
