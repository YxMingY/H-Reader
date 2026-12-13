package database

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func openTest(t testing.TB, root string, upgrade bool) *Store {
	t.Helper()
	if err := Open(root, upgrade); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := Close(); err != nil {
			t.Error(err)
		}
	})
	s, err := Current()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func scalar(t testing.TB, s *Store, q string) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(q).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func fixture(t testing.TB, path, b string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(b), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestAssetDedupRollbackAndRestart(t *testing.T) {
	root := t.TempDir()
	s := openTest(t, root, true)
	const img = "data:image/jpeg;base64,/9j/2Q=="
	key := Session{ID: "first"}
	payload := map[string]any{"session_id": "first", "messages": []any{map[string]any{"attachments": []string{img, img}, "content": "kept"}}, "llm_state_json": `{"image_url":{"url":"` + img + `"}}`}
	if err := key.Save(payload); err != nil {
		t.Fatal(err)
	}
	if err := key.Save(payload); err != nil {
		t.Fatal(err)
	}
	if scalar(t, s, "SELECT count(*) FROM change_log WHERE entity='chat_messages'") != 1 {
		t.Fatal("unchanged message was logged twice")
	}
	payload["session_id"] = "second"
	if err := (Session{ID: "second"}).Save(payload); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(s.dir, "assets", "*", "*"))
	if len(files) != 1 || scalar(t, s, "SELECT count(*) FROM assets") != 1 || scalar(t, s, "SELECT count(*) FROM session_assets") != 2 {
		t.Fatal("duplicate or missing asset")
	}
	for _, table := range []string{"chat_messages", "chat_states"} {
		if scalar(t, s, "SELECT count(*) FROM "+table+" WHERE payload LIKE '%base64,%' OR payload LIKE '%/9j/2Q==%'") != 0 {
			t.Fatal("inline image remained", table)
		}
	}
	n := scalar(t, s, "SELECT count(*) FROM change_log")
	if err := key.Save(map[string]any{"session_id": "first", "messages": []any{}, "llm_state_json": "{"}); err == nil {
		t.Fatal("expected failed save")
	}
	if n != scalar(t, s, "SELECT count(*) FROM change_log") {
		t.Fatal("failed save committed changes")
	}
	if err := Close(); err != nil {
		t.Fatal(err)
	}
	s = openTest(t, root, false)
	var out struct {
		Messages []struct{ Attachments []string }
		State    string `json:"llm_state_json"`
	}
	if err := key.Load(&out); err != nil || len(out.Messages) != 1 || len(out.Messages[0].Attachments) != 2 || out.Messages[0].Attachments[1] != img || !strings.Contains(out.State, img) {
		t.Fatalf("failed round trip: %+v %v", out, err)
	}
	if err := key.Delete(); err != nil {
		t.Fatal(err)
	}
	if scalar(t, s, "SELECT count(*) FROM change_log WHERE operation='delete' AND entity='chat_messages'") != 1 || scalar(t, s, "SELECT count(*) FROM session_assets") != 1 {
		t.Fatal("cascade or deletion journal failed")
	}
	fixture(t, files[0], "broken")
	if err := (Session{ID: "second"}).Load(&out); err == nil {
		t.Fatal("corrupted asset was accepted")
	}
}

func TestConcurrentUpdatesAndRevisions(t *testing.T) {
	s := openTest(t, t.TempDir(), true)
	hash := strings.Repeat("a", 40)
	var wg sync.WaitGroup
	for range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := ChangeRecord(Notes, hash, "shared", func(raw []byte) (any, error) {
				var count int
				if raw != nil {
					if err := json.Unmarshal(raw, &count); err != nil {
						return nil, err
					}
				}
				return count + 1, nil
			}); err != nil {
				t.Error(err)
			}
			if _, err := Records[int](Notes, hash); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	result, err := Records[int](Notes, hash)
	if err != nil || len(result) != 1 || result[0] != 32 {
		t.Fatal(result, err)
	}
	if err = ChangeRecord(Notes, hash, "shared", func([]byte) (any, error) { return nil, nil }); err != nil {
		t.Fatal(err)
	}
	if scalar(t, s, "SELECT revision FROM change_log WHERE entity='notes' AND operation='delete'") != 33 {
		t.Fatal("wrong tombstone revision")
	}
	if err = check(s.db); err != nil {
		t.Fatal(err)
	}
}

func TestCurrentVersionIncludesConfigAndIdentity(t *testing.T) {
	root := t.TempDir()
	openTest(t, root, true)
	first, err := CurrentVersion(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	fixture(t, filepath.Join(root, "config", "preferences.json"), `{"hreader.pdfReadingMode":"continuous"}`)
	second, err := CurrentVersion(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if first == second || first.Device != second.Device || first.Sequence != second.Sequence {
		t.Fatalf("configuration change was not isolated in version: %+v / %+v", first, second)
	}
	if err := Close(); err != nil {
		t.Fatal(err)
	}
	openTest(t, root, false)
	third, err := CurrentVersion(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if third.Device != first.Device || third.Sequence != first.Sequence || third.Config != second.Config {
		t.Fatalf("version was not stable across reopen: %+v / %+v", second, third)
	}
}

func TestMigrationRetryAndMissingDatabase(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "data")
	hash := strings.Repeat("b", 40)
	path := filepath.Join(dir, "books", hash, "notes.json")
	fixture(t, path, `{"version":1,"notes":[{"id":"one"},{"id":"one"}]}`)
	if err := Open(root, true); err == nil {
		t.Fatal("duplicate accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, "hreader.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("partial database published")
	}
	fixture(t, path, `{"version":1,"notes":[{"id":"one"}]}`)
	if err := migrate(dir); err != nil {
		t.Fatal(err)
	}
	s := openTest(t, root, true)
	if scalar(t, s, "SELECT count(*) FROM notes") != 1 {
		t.Fatal("duplicate import")
	}
	if err := Close(); err != nil {
		t.Fatal(err)
	}
	fixture(t, path, `{"version":1,"notes":[]}`)
	if err := Open(root, true); err == nil {
		t.Fatal("changed legacy data not detected")
	}
	if err := Open(t.TempDir(), false); err == nil {
		t.Fatal("missing database silently recreated")
	}
}

// Run explicitly with -bench=BenchmarkUpgrade -benchtime=1x. Excludes fixture
// generation. Each of 1,000 books has six reading/index files and 30 sessions.
func BenchmarkUpgrade(b *testing.B) {
	for range b.N {
		b.StopTimer()
		root := b.TempDir()
		for n := range 1000 {
			hash := fmt.Sprintf("%040x", n)
			dir := filepath.Join(root, "data", "books", hash)
			fixture(b, filepath.Join(dir, "metadata.json"), `{"filename":"book.pdf","book_hash":"`+hash+`"}`)
			fixture(b, filepath.Join(dir, "progress.json"), `{"page":4,"updated_at":"2026-01-01T00:00:00Z"}`)
			fixture(b, filepath.Join(dir, "notes.json"), `{"version":1,"notes":[{"id":"n","text":"test"}]}`)
			fixture(b, filepath.Join(dir, "highlights.json"), `{"version":1,"highlights":[{"id":"h"}]}`)
			fixture(b, filepath.Join(dir, "annotations.json"), `[{"id":"a"}]`)
			var summaries []string
			const messages = `"messages":[{"role":"user","content":"question"},{"role":"assistant","content":"answer"}]`
			for j := range 30 {
				id := fmt.Sprintf("s_%d", j)
				if j < 10 {
					summaries = append(summaries, `{"session_id":"`+id+`"}`)
					fixture(b, filepath.Join(dir, "chat", "sessions", id+".json"), `{"session_id":"`+id+`",`+messages+`}`)
				} else {
					id = strings.Repeat("A", 25) + string(rune('A'+j-10))
					fixture(b, filepath.Join(dir, "inline", id+".json"), `{"id":"`+id+`","version":1,"anchor":{"pageNum":1},`+messages+`}`)
				}
			}
			fixture(b, filepath.Join(dir, "chat", "index.json"), `{"sessions":[`+strings.Join(summaries, ",")+`]}`)
		}
		b.StartTimer()
		s := openTest(b, root, true)
		b.StopTimer()
		if scalar(b, s, "SELECT count(*) FROM chat_messages") != 60000 {
			b.Fatal("message count")
		}
		b.ReportMetric(float64(scalar(b, s, "PRAGMA page_count")*scalar(b, s, "PRAGMA page_size"))/(1<<20), "MiB")
		start := time.Now()
		for n := range 1000 {
			if _, err := Progress(fmt.Sprintf("%040x", n)); err != nil {
				b.Fatal(err)
			}
		}
		b.ReportMetric(float64(time.Since(start).Microseconds())/1000, "us/lookup")
		if err := Close(); err != nil {
			b.Fatal(err)
		}
		start = time.Now()
		openTest(b, root, false)
		b.ReportMetric(float64(time.Since(start).Microseconds())/1000, "ms/reopen")
		if err := Close(); err != nil {
			b.Fatal(err)
		}
	}
}

func TestImportImageAndStableIdentity(t *testing.T) {
	const image = "data:image/png;base64,AQID"
	const original = `{"session_id":"shared","messages":[{"role":"user","content":"test","attachments":["` + image + `"]}],"llm_state_json":"{\"turns\":[],\"image_url\":{\"url\":\"` + image + `\"}}"}`
	var firstID string
	for range 2 {
		root := t.TempDir()
		path := filepath.Join(root, "data", "library", "chat", "sessions", "shared.json")
		fixture(t, path, original)
		s := openTest(t, root, true)
		var id string
		if err := s.db.QueryRow("SELECT id FROM chat_messages").Scan(&id); err != nil {
			t.Fatal(err)
		}
		if firstID != "" && id != firstID {
			t.Fatal("same message imported with different IDs")
		}
		firstID = id
		if scalar(t, s, "SELECT count(*) FROM assets") != 1 {
			t.Fatal("duplicate asset")
		}
		var restored struct {
			Messages []struct{ Attachments []string }
			State    string `json:"llm_state_json"`
		}
		if err := (Session{ID: "shared"}).Load(&restored); err != nil {
			t.Fatal(err)
		}
		if len(restored.Messages) != 1 || len(restored.Messages[0].Attachments) != 1 || restored.Messages[0].Attachments[0] != image || !strings.Contains(restored.State, image) {
			t.Fatal("image lost")
		}
		if b, err := os.ReadFile(path); err != nil || string(b) != original {
			t.Fatal("legacy file was modified", err)
		}
		if err := Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPinAndSessionRollbackTogether(t *testing.T) {
	s := openTest(t, t.TempDir(), true)
	session := Session{Book: strings.Repeat("c", 40), ID: "s"}
	original := map[string]any{"session_id": "s", "title": "old"}
	if err := session.Save(original); err != nil {
		t.Fatal(err)
	}
	n := scalar(t, s, "SELECT count(*) FROM change_log")
	original["title"] = "new"
	if err := session.SaveWithPins(original, nil, []map[string]string{{"id": "ok"}, {"id": ""}}); err == nil {
		t.Fatal("invalid pin accepted")
	}
	var stored struct{ Title string }
	if err := session.Load(&stored); err != nil || stored.Title != "old" || scalar(t, s, "SELECT count(*) FROM annotations") != 0 || scalar(t, s, "SELECT count(*) FROM change_log") != n {
		t.Fatal("partial session write", err)
	}
}
