package backup

import (
	"os"
	"path/filepath"
	"testing"

	"hreader/services/config"
	"hreader/services/database"
	"hreader/services/storage"
)

func TestPromptBackupScopeAndLegacyRestore(t *testing.T) {
	root, books := fixture(t)
	export := func(name string, opt Options) string {
		t.Helper()
		path := filepath.Join(root, name+".hreader")
		must(t, Export(t.Context(), path, opt, nil))
		return path
	}
	defaults := export("defaults", Options{Full: true})
	// Simulate archives produced before the independent file existed.
	path, err := storage.Path("data", "prompts.json")
	must(t, err)
	must(t, os.Remove(path))
	old := export("old", Options{Full: true})
	path, err = storage.Path("config", "preferences.json")
	must(t, err)
	must(t, storage.WriteJSON(path, map[string]string{config.LegacyInlinePrompt: "legacy inline", "hreader.pdfReadingMode": "allowed"}))
	legacy := export("legacy", Options{Full: true, Preferences: true})
	must(t, (&config.PreferenceService{}).Save(map[string]string{"hreader.pdfReadingMode": "allowed"}))
	svc := &config.PromptService{}
	side := "saved sidebar"
	_, err = svc.Save("sidebar", &side)
	must(t, err)
	full := export("full", Options{Full: true})
	selected := export("selected", Options{Paths: books[:1]})
	if unpack(t, selected)[database.PromptFile] != nil {
		t.Fatal("prompts leaked into selected books")
	}
	restore := func(file, sidebar, inline string) {
		t.Helper()
		job, _ := preview(t, file, "restore")
		_, err := job.Commit(t.Context(), nil, false)
		must(t, err)
		got, err := svc.Load()
		must(t, err)
		if got.Sidebar != sidebar || got.Inline != inline {
			t.Fatal(file, got)
		}
	}
	restore(selected, side, "")
	restore(old, side, "")
	restore(legacy, "", "legacy inline")
	restore(full, side, "")
	restore(defaults, "", "")
}
