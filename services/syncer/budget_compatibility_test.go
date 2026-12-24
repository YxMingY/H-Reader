package syncer

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"hreader/services/database"
)

// The fixture device protocol is stable at 9adbf33. An optional independently
// compiled test executable from that revision exercises the real old node.
func startBudgetPeer(t *testing.T, ctx context.Context, root, executable string) fixtureDevice {
	t.Helper()
	if executable == "" {
		return startPreviewFixture(t, ctx, root)
	}
	cmd := exec.CommandContext(ctx, executable, "-test.run=^TestSyncPreviewFixtureDevice$")
	cmd.Env = append(os.Environ(), "HREADER_SYNC_FIXTURE_ROOT="+root)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stopped := false
	stop := func() {
		if !stopped {
			stopped = true
			_ = in.Close()
			if err := cmd.Wait(); err != nil && ctx.Err() == nil {
				t.Error(err)
			}
		}
	}
	t.Cleanup(stop)
	return fixtureDevice{stdin: in, out: bufio.NewReader(out), root: root, stop: stop}
}

func seedBudgetPeer(t *testing.T, root, id string) map[string]any {
	t.Helper()
	if err := database.Open(root, false); err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	doc := map[string]any{
		"session_id": id, "context_budget": 32768,
		"messages": []any{
			map[string]any{"role": "user", "content": "合成 PDF 问题", "attachments": []string{"data:image/jpeg;base64,/9j/2Q=="}},
			map[string]any{"role": "assistant", "content": "Synthetic answer"},
		},
		"llm_state_json": `{"turns":[{"user":{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/jpeg;base64,/9j/2Q=="}}]},"assistant":{"role":"assistant","content":"Synthetic answer"},"evidence":"page 1"}],"trace":"Synthetic summary","summary_covered_turns":1,"trace_history":[{"turn_count":1,"trace_state":"Synthetic summary"}],"max_history":0}`,
	}
	s := database.Session{Book: peerTestBook, ID: id}
	doc["messages"] = append(doc["messages"].([]any), map[string]any{"role": "user", "content": "removed"})
	if err := s.Save(doc); err != nil {
		t.Fatal(err)
	}
	doc["messages"] = doc["messages"].([]any)[:2]
	if err := s.Save(doc); err != nil {
		t.Fatal(err)
	}
	// Ordinary sync only tracks the reading-mode setting. The local preferences
	// retain different custom role strings on the two devices.
	prefs := map[string]string{
		"hreader.sidebarSystemPrompt": id + " sidebar",
		"hreader.inlineSystemPrompt":  id + " inline",
		"hreader.pdfReadingMode":      "allowed",
	}
	path := filepath.Join(root, "config", "preferences.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(prefs)
	if err != nil {
		t.Fatal(err)
	}
	if err = database.TrackSettings("preferences", map[string]any{"pdfReadingMode": "allowed"}, func() error {
		return os.WriteFile(path, raw, 0600)
	}); err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestBudgetCompatibilityPairedDevices(t *testing.T) {
	aRoot, bRoot := makePreviewFixtureProfiles(t, false)
	aDoc := seedBudgetPeer(t, aRoot, "current-budget")
	bDoc := seedBudgetPeer(t, bRoot, "other-budget")
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	t.Cleanup(cancel)
	a := startBudgetPeer(t, ctx, aRoot, "")
	b := startBudgetPeer(t, ctx, bRoot, os.Getenv("HREADER_BUDGET_OLD_SYNC_TEST"))
	pa, pb := connectWriteFixtures(t, ctx, a, b)

	a.ask(t, fixtureRequest{Action: "fork-pin", Token: "current branch"})
	b.ask(t, fixtureRequest{Action: "fork-pin", Token: "other branch"})
	b.ask(t, fixtureRequest{Action: "inline-sample"})
	var stable [2]database.Version
	for i, d := range []fixtureDevice{a, b, a, b} {
		p := d.ask(t, fixtureRequest{Action: "preview", ID: []string{pa, pb}[i%2]}).Preview
		d.ask(t, fixtureRequest{Action: "confirm", ID: []string{pa, pb}[i%2], Token: p.Confirmation})
		for j, device := range []fixtureDevice{a, b} {
			got := device.ask(t, fixtureRequest{Action: "business"}).Business
			if got.Sessions != 5 || got.Assets != 1 || got.Inline != 1 || got.Pins != 2 || got.BranchPins != 1 {
				t.Fatalf("round %d: %+v", i, got)
			}
			current := device.ask(t, fixtureRequest{Action: "clock"}).Clocks.Version
			if i == 1 {
				stable[j] = current
			}
			if i > 1 && stable[j] != current {
				t.Fatalf("repeated synchronization changed version: %d, before=%+v, after=%+v", j, stable[j], current)
			}
		}
	}
	// Stop both real service processes before checking their independent stores.
	a.stop()
	b.stop()
	for i, root := range []string{aRoot, bRoot} {
		if err := database.Open(root, false); err != nil {
			t.Fatal(err)
		}
		before, err := database.CurrentVersion(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []map[string]any{aDoc, bDoc} {
			var got map[string]any
			if err := (database.Session{Book: peerTestBook, ID: want["session_id"].(string)}).Load(&got); err != nil {
				t.Fatal(err)
			}
			normalize := func(doc map[string]any) map[string]any {
				raw, err := json.Marshal(doc)
				if err != nil {
					t.Fatal(err)
				}
				var cleaned map[string]any
				if err := json.Unmarshal(raw, &cleaned); err != nil {
					t.Fatal(err)
				}
				var state any
				if err := json.Unmarshal([]byte(cleaned["llm_state_json"].(string)), &state); err != nil {
					t.Fatal(err)
				}
				cleaned["llm_state_json"] = state
				return cleaned
			}
			if !reflect.DeepEqual(normalize(want), normalize(got)) {
				t.Fatalf("session changed: %#v", got)
			}
		}
		after, err := database.CurrentVersion(t.Context())
		if err != nil || before != after {
			t.Fatal("reading changed version", before, after, err)
		}
		if err := database.Close(); err != nil {
			t.Fatal(err)
		}
		prefs, err := os.ReadFile(filepath.Join(root, "config", "preferences.json"))
		if err != nil {
			t.Fatal(err)
		}
		var keys map[string]string
		if err := json.Unmarshal(prefs, &keys); err != nil {
			t.Fatal(err)
		}
		id := []string{"current-budget", "other-budget"}[i]
		if keys["hreader.sidebarSystemPrompt"] != id+" sidebar" || keys["hreader.inlineSystemPrompt"] != id+" inline" {
			t.Fatal("local prompt propagated", keys)
		}
		db, err := sql.Open("sqlite", filepath.Join(root, "data", "hreader.db")+"?mode=ro")
		if err != nil {
			t.Fatal(err)
		}
		for table, want := range map[string]int{"chat_states": 2, "chat_rollbacks": 2, "chat_branches": 1, "session_assets": 2} {
			var n int
			if err := db.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil || n != want {
				t.Fatal(table, n, want, err)
			}
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
