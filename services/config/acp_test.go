package config

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"hreader/services/database"
	"hreader/services/storage"
)

func TestACPLegacyAgentsMigrateToCustomSource(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("USERPROFILE", dir)
	t.Cleanup(func() { _ = database.Close() })
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Chdir(dir)
	InvalidateConfigCache()
	t.Cleanup(InvalidateConfigCache)

	path, err := storage.Path("config", "settings.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	legacyPath := filepath.Join(dir, "config.json")
	legacy := `{
		"acp": {
			"version": 1,
			"agents": [
				{"id": "old-codex", "name": "Codex ACP", "executable": "codex-acp.exe", "args": ["--stdio"]}
			],
			"default_agent": "old-codex"
		}
	}`
	if err := os.WriteFile(legacyPath, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := GetConfig()
	settings := cfg.ReadACPSettings()
	if settings.DefaultAgent != "old-codex" || len(settings.Agents) != 1 {
		t.Fatalf("legacy selection was not preserved: %+v", settings)
	}
	agent := settings.Agents[0]
	if agent.ID != "old-codex" || agent.AgentSource() != ACPAgentSourceCustom ||
		agent.Executable != "codex-acp.exe" || !reflect.DeepEqual(agent.Args, []string{"--stdio"}) {
		t.Fatalf("legacy agent was not read as custom: %+v", agent)
	}
	if err := cfg.UpdateACPSettings(func(*ACPSettings) error { return nil }); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(`"source": "custom"`)) || !bytes.Contains(data, []byte(`"version": 2`)) {
		t.Fatalf("migrated config was not written: %s", data)
	}
}

func TestACPSettingsPersistWithoutTouchingAPISettings(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("USERPROFILE", dir)
	t.Cleanup(func() { _ = database.Close() })
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Chdir(dir)
	InvalidateConfigCache()
	t.Cleanup(InvalidateConfigCache)

	cfg := GetConfig()
	if err := cfg.UpdateAPISettings(func(settings *APISettings) error {
		settings.Profiles = []APIProfile{{ID: "profile", Name: "Synthetic", Provider: "openai", APIKey: "synthetic-key", Models: []string{"model"}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := cfg.UpdateACPSettings(func(settings *ACPSettings) error {
		settings.Agents = []ACPAgentConfig{{ID: "agent", Name: "Synthetic ACP", Executable: "codex-acp.exe", Args: []string{"--stdio"}}}
		settings.DefaultAgent = "agent"
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	path, err := storage.Path("config", "settings.json")
	if err != nil {
		t.Fatal(err)
	}
	reopened := &Config{}
	if err := reopened.LoadFromFile(); err != nil {
		t.Fatal(err)
	}
	acp := reopened.ReadACPSettings()
	if acp.DefaultAgent != "agent" || len(acp.Agents) != 1 ||
		acp.Agents[0].ID != "agent" || !reflect.DeepEqual(acp.Agents[0].Args, []string{"--stdio"}) {
		t.Fatalf("ACP settings were not restored: %+v", acp)
	}
	api := reopened.ReadAPISettings()
	if len(api.Profiles) != 1 || api.Profiles[0].APIKey != "synthetic-key" {
		t.Fatalf("ACP save changed API settings: %+v", api)
	}
	if err := reopened.SetDefaultFolder(filepath.Join(dir, "books")); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(`"default_agent": "agent"`)) {
		t.Fatal("library settings update lost the ACP configuration")
	}
}
