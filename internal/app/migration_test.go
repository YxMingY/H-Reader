package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"hreader/services/chat"
	"hreader/services/config"
	"hreader/services/database"
)

func TestMigrationWindow(t *testing.T) {
	for _, legacy := range []bool{true, false} {
		dir := t.TempDir()
		for _, name := range []string{"HOME", "USERPROFILE", "XDG_CONFIG_HOME", "APPDATA"} {
			t.Setenv(name, dir)
		}
		t.Chdir(dir)
		config.InvalidateConfigCache()
		if legacy {
			if err := os.WriteFile("config.json", []byte("{"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		m := newMigrationService(&chat.ChatService{})
		wait := func(want string) {
			t.Helper()
			deadline := time.Now().Add(10 * time.Second)
			for m.Status().State == "running" && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			if got := m.Status(); got.State != want {
				t.Fatalf("want %s got %+v", want, got)
			}
		}
		if legacy {
			wait("waiting")
			m.Start()
			wait("failed")
			if m.EnterLibrary() == nil || m.Status().Detail == "" {
				t.Fatal("failure did not block library")
			}
			if err := os.WriteFile("config.json", []byte("{}"), 0600); err != nil {
				t.Fatal(err)
			}
			base, _ := os.UserConfigDir()
			sessions := filepath.Join(base, "hreader", "data", "library", "chat", "sessions")
			if err := os.MkdirAll(sessions, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(sessions, "s.json"), []byte(`{"session_id":"s","messages":[{"role":"user"}]}`), 0600); err != nil {
				t.Fatal(err)
			}
			m.Start()
			m.Start()
			wait("done")
			if p := m.Status().Progress; p.Messages != 1 || p.Sessions != 1 {
				t.Fatal(p)
			}
			if err := m.EnterLibrary(); err != nil {
				t.Fatal(err)
			}
		}
		wait("ready")
		database.Close()
		config.InvalidateConfigCache()
		m = newMigrationService(&chat.ChatService{})
		wait("ready")
		database.Close()
		config.InvalidateConfigCache()
	}
}
