package config

import (
	"testing"

	"hreader/services/database"
)

func TestPortableSettingsVersions(t *testing.T) {
	root := t.TempDir()
	for _, key := range []string{"HOME", "APPDATA", "USERPROFILE", "XDG_CONFIG_HOME"} {
		t.Setenv(key, root)
	}
	t.Chdir(root)
	defer database.Close()
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	save := func(key, model string) {
		t.Helper()
		if err := cfg.UpdateAPISettings(func(api *APISettings) error {
			api.Profiles = []APIProfile{{ID: "qa", APIKey: key, Models: []string{model}}}
			api.Sidebar = APISelection{ProfileID: "qa", Model: model}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	versions := func() map[string]database.Change {
		t.Helper()
		rows, err := database.Versions("settings")
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]database.Change{}
		for _, r := range rows {
			out[r.Record] = r
		}
		return out
	}
	save("test-key", "model1")
	a := versions()
	save("test-key", "model2")
	b := versions()
	save("replacement", "model2")
	c := versions()
	if len(a) != 4 || a["api:key:qa"] != b["api:key:qa"] || b["api:profile:qa"] == a["api:profile:qa"] || b["api:sidebar"] == a["api:sidebar"] || b["api:key:qa"] == c["api:key:qa"] || b["api:profile:qa"] != c["api:profile:qa"] {
		t.Fatal(a, b, c)
	}
	prefs := &PreferenceService{}
	if _, err := prefs.Initialize(map[string]string{"hreader.pdfReadingMode": "allowed"}); err != nil {
		t.Fatal(err)
	}
	initial := versions()["preferences:pdfReadingMode"]
	if err := prefs.Save(map[string]string{"hreader.pdfReadingMode": "allowed", "theme": "dark"}); err != nil {
		t.Fatal(err)
	}
	d := versions()
	if len(d) != 5 || d["preferences:pdfReadingMode"] != initial {
		t.Fatal(d)
	}
	if err := prefs.Save(map[string]string{"hreader.pdfReadingMode": "disabled"}); err != nil {
		t.Fatal(err)
	}
	if versions()["preferences:pdfReadingMode"] == initial {
		t.Fatal("mode not tracked")
	}
}

func TestPromptMigrationAndReset(t *testing.T) {
	root := t.TempDir()
	for _, key := range []string{"HOME", "APPDATA", "USERPROFILE", "XDG_CONFIG_HOME"} {
		t.Setenv(key, root)
	}
	t.Chdir(root)
	defer database.Close()
	if _, err := LoadConfig(); err != nil {
		t.Fatal(err)
	}
	legacy := map[string]string{LegacySidebarPrompt: "侧栏\nA", LegacyInlinePrompt: "原地问 B", "theme": "dark"}
	writeOld := func() {
		t.Helper()
		if err := writeSettings(legacy, "config", "preferences.json"); err != nil {
			t.Fatal(err)
		}
	}
	writeOld()
	prefs := &PreferenceService{}
	check := func() {
		t.Helper()
		values, err := prefs.Initialize(nil)
		if err != nil || len(values) != 1 || values["theme"] != "dark" {
			t.Fatal(values, err)
		}
		var disk map[string]string
		if err := readOptional(&disk, "config", "preferences.json"); err != nil || len(disk) != 1 || disk["theme"] != "dark" {
			t.Fatal(disk, err)
		}
	}
	check()
	versions, err := database.Versions("settings")
	if err != nil || len(versions) != 2 {
		t.Fatal(versions, err)
	}
	for _, v := range versions {
		if !IsPromptID(v.Record) || v.ChangedMS != 0 {
			t.Fatal(v)
		}
	}
	svc := &PromptService{}
	p, err := svc.Save("sidebar", nil)
	if err != nil || p.Sidebar != "" || p.Inline != legacy[LegacyInlinePrompt] {
		t.Fatal(p, err)
	}
	if _, err = svc.Save("inline", nil); err != nil {
		t.Fatal(err)
	}
	writeOld()
	check()
	p, err = svc.Load()
	if err != nil || p != (PromptSettings{Version: 1}) {
		t.Fatal(p, err)
	}
	versions, err = database.Versions("settings")
	if err != nil || len(versions) != 2 {
		t.Fatal(versions, err)
	}
	for _, v := range versions {
		if v.Operation != "delete" || v.ChangedMS == 0 {
			t.Fatal(v)
		}
	}
}
