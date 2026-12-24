package config

import (
	"hreader/services/database"
	"sync"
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
	if prefs != nil {
		return prefs, trackPreferences(prefs, nil)
	}
	if err := writeSettings(legacy, "config", "preferences.json"); err != nil {
		return nil, err
	}
	return legacy, trackPreferences(legacy, nil)
}
func (s *PreferenceService) Save(prefs map[string]string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return trackPreferences(prefs, func() error { return writeSettings(prefs, "config", "preferences.json") })
}

func trackPreferences(prefs map[string]string, publish func() error) error {
	entries := map[string]any{}
	if mode, ok := prefs["hreader.pdfReadingMode"]; ok {
		entries["pdfReadingMode"] = mode
	}
	return database.TrackSettings("preferences", entries, publish)
}

// ReadPromptOverrides reads only local settings. Unlike Initialize this has no
// migration, tracking or write side effects, including during draft previews.
func ReadPromptOverrides() (sidebar, inline string, err error) {
	var prefs map[string]string
	if err = readOptional(&prefs, "config", "preferences.json"); err != nil {
		return "", "", err
	}
	return prefs["hreader.sidebarSystemPrompt"], prefs["hreader.inlineSystemPrompt"], nil
}
