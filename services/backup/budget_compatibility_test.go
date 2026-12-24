package backup

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"hreader/services/config"
	"hreader/services/database"
	"hreader/services/storage"
)

const compatibilityBook = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const compatibilityImage = "data:image/png;base64,QUJD"

var compatibilityPreferences = map[string]string{
	"hreader.sidebarSystemPrompt": "合成侧栏角色\n$E=mc^2$",
	"hreader.inlineSystemPrompt":  "Synthetic inline role\nTranslate.",
}

func compatibilitySession() map[string]any {
	return map[string]any{
		"session_id": "budget-compatibility", "context_budget": 32768,
		"scope_type": "book", "book_hash": compatibilityBook, "schema_version": 1,
		"messages": []any{
			map[string]any{"role": "user", "content": "请解释 **公式** $E=mc^2$", "attachments": []string{compatibilityImage}, "pdfAnchor": map[string]any{"pageNum": 1, "quote": "Synthetic evidence"}},
			map[string]any{"role": "assistant", "content": "质量和能量等价", "pdfSources": []any{map[string]any{"pageNum": 1, "quote": "Synthetic evidence"}}},
			map[string]any{"role": "user", "content": "Follow up"},
			map[string]any{"role": "assistant", "content": "Second answer"},
		},
		"llm_state_json": `{"turns":[{"evidence":"page 1 Synthetic evidence","user":{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,QUJD"}}]},"assistant":{"role":"assistant","content":"质量和能量等价"}},{"user":{"role":"user","content":"Follow up"},"assistant":{"role":"assistant","content":"Second answer"}}],"trace":"Saved summary","summary_covered_turns":1,"trace_history":[{"turn_count":1,"trace_state":"Saved summary"}],"max_history":0,"request_options":{"MaxTokens":1024}}`,
	}
}

func compatibilityInline() map[string]any {
	return map[string]any{
		"id": "synthetic-inline", "version": 1,
		"anchor":         map[string]any{"pageNum": 1, "x": 0.25, "y": 0.2, "quote": "Synthetic evidence"},
		"messages":       []any{map[string]any{"role": "user", "content": "Local question"}, map[string]any{"role": "assistant", "content": "Local answer"}},
		"llm_state_json": `{"turns":[{"user":{"role":"user","content":"Local question"},"assistant":{"role":"assistant","content":"Local answer"}}],"window_size":6,"max_history":0}`,
	}
}

func compatibilityProfile(t *testing.T, root string) string {
	t.Helper()
	for _, key := range []string{"HOME", "APPDATA", "USERPROFILE", "XDG_CONFIG_HOME"} {
		t.Setenv(key, root)
	}
	t.Chdir(root)
	_, err := config.LoadConfig()
	must(t, err)
	path, err := storage.Path()
	must(t, err)
	return path
}

func seedBudgetCompatibility(t *testing.T) {
	t.Helper()
	_, err := (&config.PreferenceService{}).Initialize(compatibilityPreferences)
	must(t, err)
	s := database.Session{ID: "budget-compatibility", Book: compatibilityBook}
	doc := compatibilitySession()
	// Exercise a real storage rollback rather than fabricating a rollback row.
	doc["messages"] = append(doc["messages"].([]any), map[string]any{"role": "user", "content": "Removed question"})
	must(t, s.Save(doc))
	must(t, s.Save(compatibilitySession()))
	must(t, (database.Session{Book: compatibilityBook, ID: "synthetic-inline", Inline: true}).Save(compatibilityInline()))
	must(t, database.ChangeRecord(database.Notes, compatibilityBook, "inline-note", func([]byte) (any, error) {
		return map[string]any{"text": "Attached note", "inlineConversationId": "synthetic-inline"}, nil
	}))
	must(t, database.ChangeRecord(database.Highlights, compatibilityBook, "synthetic-highlight", func([]byte) (any, error) {
		return map[string]any{"text": "Synthetic evidence", "pageNum": 1}, nil
	}))
}

func assertBudgetCompatibility(t *testing.T, root string) {
	t.Helper()
	before, err := database.CurrentVersion(t.Context())
	must(t, err)
	for _, tc := range []struct {
		session database.Session
		want    map[string]any
	}{
		{database.Session{Book: compatibilityBook, ID: "budget-compatibility"}, compatibilitySession()},
		{database.Session{Book: compatibilityBook, ID: "synthetic-inline", Inline: true}, compatibilityInline()},
	} {
		var got map[string]any
		must(t, tc.session.Load(&got))
		want, err := json.Marshal(tc.want)
		must(t, err)
		raw, err := json.Marshal(got)
		must(t, err)
		// Compare semantic JSON including the full nested model state. Asset
		// externalization can reorder keys in this JSON string.
		normalize := func(data []byte) map[string]any {
			var doc map[string]any
			must(t, json.Unmarshal(data, &doc))
			var state any
			must(t, json.Unmarshal([]byte(doc["llm_state_json"].(string)), &state))
			doc["llm_state_json"] = state
			return doc
		}
		if !reflect.DeepEqual(normalize(want), normalize(raw)) {
			t.Fatalf("session %s changed: %s", tc.session.ID, raw)
		}
	}
	prefs, err := (&config.PreferenceService{}).Initialize(nil)
	must(t, err)
	sidebar, inline, err := config.ReadPromptOverrides()
	must(t, err)
	if sidebar != compatibilityPreferences[config.LegacySidebarPrompt] || inline != compatibilityPreferences[config.LegacyInlinePrompt] {
		t.Fatal("prompt migration lost text")
	}
	for key := range compatibilityPreferences {
		if _, ok := prefs[key]; ok {
			t.Fatal("legacy prompt left in preferences")
		}
	}
	after, err := database.CurrentVersion(t.Context())
	must(t, err)
	if before != after {
		t.Fatalf("read changed version: before=%+v, after=%+v", before, after)
	}
	db, err := sql.Open("sqlite", filepath.Join(root, "data", "hreader.db")+"?mode=ro")
	must(t, err)
	defer db.Close()
	for table, want := range map[string]int{
		"chat_sessions": 2, "chat_messages": 6, "chat_states": 2,
		"chat_rollbacks": 1, "inline_anchors": 1, "session_assets": 1,
		"assets": 1, "notes": 1, "highlights": 1,
	} {
		var count int
		must(t, db.QueryRow("SELECT count(*) FROM "+table).Scan(&count))
		if count != want {
			t.Fatalf("%s has %d rows, want %d", table, count, want)
		}
	}
	var hash string
	must(t, db.QueryRow("SELECT hash FROM assets").Scan(&hash))
	if hash != "b5d4045c3f466fa91fe2cc6abe79232a1a57cdf104f7a26e716e0a1e2789df78" {
		t.Fatal("attachment hash changed", hash)
	}
}

// Set HREADER_BUDGET_COMPAT_ROOT to a dedicated temporary directory to preserve
// the SQLite and backup artifacts for running this same test at another revision.
// HREADER_BUDGET_COMPAT_IMPORT instead reads the supplied archive into a new
// profile and writes an independent exported archive for the reverse check.
func TestBudgetStorageCompatibility(t *testing.T) {
	root := os.Getenv("HREADER_BUDGET_COMPAT_ROOT")
	if root == "" {
		root = t.TempDir()
	}
	profile := compatibilityProfile(t, root)
	defer func() { must(t, database.Close()) }()
	if source := os.Getenv("HREADER_BUDGET_COMPAT_IMPORT"); source != "" {
		job, _ := preview(t, source, "merge")
		_, err := job.Commit(t.Context(), nil, true)
		must(t, err)
		_, p := preview(t, source, "merge")
		if p.Added+p.Updated+p.Deleted+p.Branches+len(p.Conflicts) != 0 {
			t.Fatal("backup replay", p)
		}
	} else if os.Getenv("HREADER_BUDGET_COMPAT_READ_ONLY") == "" {
		seedBudgetCompatibility(t)
	}
	assertBudgetCompatibility(t, profile)
	for _, include := range []bool{true, false} {
		path := filepath.Join(root, "minimal.hreader")
		if include {
			path = filepath.Join(root, "full.hreader")
		}
		must(t, Export(t.Context(), path, Options{Full: true, Preferences: include}, nil))
		files := unpack(t, path)
		prefs := string(files["config/preferences.json"])
		var p config.PromptSettings
		must(t, json.Unmarshal(files[database.PromptFile], &p))
		if p.Sidebar != compatibilityPreferences[config.LegacySidebarPrompt] || p.Inline != compatibilityPreferences[config.LegacyInlinePrompt] {
			t.Fatal("missing backup prompts")
		}
		for key := range compatibilityPreferences {
			if strings.Contains(prefs, key) {
				t.Fatalf("unexpected preference export (include=%v): %s", include, prefs)
			}
		}
	}
}
