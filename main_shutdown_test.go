package main

import (
	"strings"
	"testing"

	"hreader/services/database"
)

func TestReadingOnApplicationExit(t *testing.T) {
	for _, tc := range []struct {
		name     string
		shutdown bool
	}{{"last window without shutdown hook", false}, {"shutdown hook then fallback", true}} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			must(database.Open(root, true))
			t.Cleanup(func() { must(database.Close()) })
			hash := strings.Repeat("a", 40)
			view, err := database.BeginReading(hash, "Test.pdf")
			must(err)
			must(database.TrackReadingPage(view.Token, 3))
			// A exited first. Its synced page does not move B's active reader.
			must(database.SaveProgress(hash, "Test.pdf", 7))
			before, err := database.ReadingStateFor(hash)
			must(err)
			var saved database.ReadingState
			if tc.shutdown {
				saveReadingOnExit()
				saved, err = database.ReadingStateFor(hash)
				must(err)
			}
			closeDatabaseOnExit()
			if _, err := database.Current(); err == nil {
				t.Fatal("database still open")
			}
			must(database.Open(root, false))
			got, err := database.ReadingStateFor(hash)
			must(err)
			if got.Page != 3 || got.Revision == "" || got.Revision == before.Revision {
				t.Fatalf("expected a new revision for page 3 after reopening, got %+v", got)
			}
			if tc.shutdown && got != saved {
				t.Fatalf("fallback rewrote the completed exit: %+v -> %+v", saved, got)
			}
		})
	}
}
