package config

import (
	"maps"
	"sync"

	"hreader/services/database"
)

type PreferenceService struct{ mu sync.Mutex }

// Initialize imports the WebView's previous settings only on first use.
func (s *PreferenceService) Initialize(legacy map[string]string) (map[string]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := InitializeStorage(); err != nil {
		return nil, err
	}
	var prefs map[string]string
	if err := readOptional(&prefs, "config", "preferences.json"); err != nil {
		return nil, err
	}
	fresh := prefs == nil
	if fresh {
		prefs = maps.Clone(legacy)
		if prefs == nil {
			prefs = map[string]string{}
		}
	}
	before := len(prefs)
	if err := migratePrompts(prefs); err != nil {
		return nil, err
	}
	if fresh || len(prefs) != before {
		if err := writeSettings(prefs, "config", "preferences.json"); err != nil {
			return nil, err
		}
	}
	return prefs, trackPreferences(prefs, nil)
}
func (s *PreferenceService) Save(prefs map[string]string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	prefs = maps.Clone(prefs)
	delete(prefs, LegacySidebarPrompt)
	delete(prefs, LegacyInlinePrompt)
	return trackPreferences(prefs, func() error { return writeSettings(prefs, "config", "preferences.json") })
}

func trackPreferences(prefs map[string]string, publish func() error) error {
	entries := map[string]any{}
	if mode, ok := prefs["hreader.pdfReadingMode"]; ok {
		entries["pdfReadingMode"] = mode
	}
	return database.TrackSettings("preferences", entries, publish)
}

// ShelfPreferences reads the same persisted permissions used by the composer.
func ShelfPreferences() (map[string]string, error) {
	var prefs map[string]string
	err := readOptional(&prefs, "config", "preferences.json")
	return prefs, err
}
