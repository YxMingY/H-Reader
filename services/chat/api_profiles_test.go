package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"hreader/llmkit"
	"hreader/services/config"
	"hreader/services/database"
	"hreader/services/storage"

	openai "github.com/sashabaranov/go-openai"
)

func TestAPIProfileRoutingSurvivesRestartAndRestoresConversations(t *testing.T) {
	dir, configPath := legacyAPIConfig(t)
	legacy := `{
		"default_folder":"papers",
		"api":{
			"profiles":[
				{"id":"reading","name":"Reading","provider":"aliyun","model":"reading-model","api_key":"legacy-key"},
				{"id":"quick","name":"Quick","provider":"aliyun","model":"quick-model","api_key":"legacy-key"},
				{"id":"duplicate","name":"Duplicate","provider":"aliyun","model":"reading-model","api_key":"legacy-key"},
				{"id":"other","name":"Other","provider":"deepseek","model":"other-model","api_key":"another-key"}
			],
			"sidebar_profile_id":"reading",
			"inline_profile_id":"quick"
		}
	}`
	if err := os.WriteFile(configPath, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	bookPath := filepath.Join(dir, "paper.pdf")
	if err := os.WriteFile(bookPath, []byte("example PDF"), 0600); err != nil {
		t.Fatal(err)
	}

	type modelRequest struct {
		key, path string
		openai.ChatCompletionRequest
	}
	requests := make(chan modelRequest, 10)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request openai.ChatCompletionRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		requests <- modelRequest{key: r.Header.Get("Authorization"), path: r.URL.Path, ChatCompletionRequest: request}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"mock answer"}}]}`)
	}))
	defer api.Close()
	newService := func() *ChatService {
		t.Helper()
		cfg, err := config.LoadConfig()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.ReadDefaultFolder() != "papers" {
			t.Fatal("book folder lost")
		}
		return newChatService(cfg, func(cfg llmkit.Config) (*llmkit.Client, error) {
			if cfg.BaseURL == "" {
				if _, err := llmkit.NewClient(cfg); err != nil {
					return nil, err
				}
				cfg.BaseURL = api.URL + "/" + string(cfg.Provider)
			}
			return llmkit.NewClient(cfg)
		})
	}

	service := newService()
	settings := service.GetAPISettings()
	legacyID := settings.Selections.Sidebar.ProfileID
	if key, err := service.GetAPIProfileKey(legacyID); err != nil || key != "legacy-key" {
		t.Fatal("failed to read the saved key for the selected configuration")
	}
	if _, err := service.GetAPIProfileKey("missing"); err == nil {
		t.Fatal("reading the key for a missing configuration succeeded")
	}
	if legacyID != "reading" || settings.Selections.Inline.ProfileID != legacyID || len(settings.Profiles) != 2 ||
		settings.Selections.Sidebar.Model != "reading-model" || settings.Selections.Inline.Model != "quick-model" ||
		!reflect.DeepEqual(settings.Profiles[0].Models, []string{"reading-model", "quick-model"}) {
		t.Fatalf("old models were not merged or restored: %+v", settings)
	}
	providerPath, _ := storage.Path("data", "providers.json")
	migrated, err := os.ReadFile(providerPath)
	if err != nil || strings.Contains(string(migrated), `"sidebar_profile_id"`) {
		t.Fatalf("legacy format still on disk: %v", err)
	}
	view, err := json.Marshal(settings)
	if err != nil || strings.Contains(string(view), "legacy-key") || strings.Contains(string(view), "another-key") {
		t.Fatal("settings returned saved credentials")
	}

	sidebar, err := service.CreateSession(chatScopeBook, bookPath, "Sidebar history")
	if err != nil {
		t.Fatal(err)
	}
	inline, err := service.CreateInlineConversation(bookPath, InlineAnchor{PageNum: 1, X: 0.4, Y: 0.5, Quote: "paper excerpt"})
	if err != nil {
		t.Fatal(err)
	}
	assertRequest := func(model, key, firstQuestion, quote string) {
		t.Helper()
		req := <-requests
		if req.Model != model || req.key != "Bearer "+key {
			t.Fatalf("wrong model or credential for %q", model)
		}
		history := req.Messages
		if len(history) > 0 && history[0].Role == "system" {
			history = history[1:]
		}
		if firstQuestion != "" && (len(history) != 3 || history[0].Content != firstQuestion || history[1].Content != "mock answer") {
			t.Fatalf("missing restored conversation: %+v", req.Messages)
		}
		if quote != "" && !strings.Contains(req.Messages[0].Content, quote) {
			t.Fatal("lost PDF excerpt")
		}
	}
	sendBoth := func(service *ChatService, question, sidebarModel, sidebarKey, inlineModel, inlineKey string, continuing bool) {
		t.Helper()
		sidebarFirst, inlineFirst := "", ""
		if continuing {
			sidebarFirst, inlineFirst = "sidebar first", "inline first"
		}
		if _, err := service.SendMessageInSession(chatScopeBook, bookPath, sidebar.SessionID, "sidebar "+question, nil); err != nil {
			t.Fatal(err)
		}
		assertRequest(sidebarModel, sidebarKey, sidebarFirst, "")
		if _, err := service.SendInlineQuestion(context.Background(), bookPath, inline.ID, "inline "+question); err != nil {
			t.Fatal(err)
		}
		assertRequest(inlineModel, inlineKey, inlineFirst, "paper excerpt")
	}

	sendBoth(service, "first", "reading-model", "legacy-key", "quick-model", "legacy-key", false)
	updated, err := service.SaveAPIProfile(APIProfileInput{
		ID: legacyID, Name: "Reading", Provider: "aliyun",
		Models: []string{"quick-model", "new-reading-model", " new-fast-model ", "new-fast-model"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Selections.Sidebar != (config.APISelection{ProfileID: legacyID}) ||
		updated.Selections.Inline != settings.Selections.Inline ||
		!reflect.DeepEqual(updated.Profiles[0].Models, []string{"quick-model", "new-reading-model", "new-fast-model"}) {
		t.Fatalf("removing the selected model affected the wrong settings: %+v", updated)
	}
	duplicate, err := service.SaveAPIProfile(APIProfileInput{Name: "Duplicate", Provider: "aliyun", APIKey: "other"})
	if err != nil || len(duplicate.Profiles) != len(updated.Profiles)+1 {
		t.Fatalf("same supplier with a different key was rejected: profiles=%d err=%v", len(duplicate.Profiles), err)
	}
	if _, err := service.SaveAPISelections(APISelections{Sidebar: config.APISelection{ProfileID: legacyID, Model: "reading-model"}}); err == nil {
		t.Fatal("selection accepted a removed model")
	}
	wanted := APISelections{
		Sidebar: config.APISelection{ProfileID: legacyID, Model: "new-reading-model"},
		Inline:  config.APISelection{ProfileID: legacyID, Model: "new-fast-model"},
	}
	saved, err := service.SaveAPISelections(wanted)
	if err != nil {
		t.Fatal(err)
	}
	service = newService()
	if got := service.GetAPISettings(); !reflect.DeepEqual(got, saved) {
		t.Fatalf("API settings changed on restart: %+v", got)
	}
	sendBoth(service, "follow-up", "new-reading-model", "legacy-key", "new-fast-model", "legacy-key", true)

	custom, err := service.SaveAPIProfile(APIProfileInput{
		Name: "Custom endpoint", Provider: "custom", Models: []string{"custom-model"},
		BaseURL: api.URL + "/custom/v1/chat/completions", APIKey: "custom-key",
	})
	if err != nil {
		t.Fatal(err)
	}
	profile := custom.Profiles[len(custom.Profiles)-1]
	if profile.BaseURL != api.URL+"/custom/v1" {
		t.Fatalf("endpoint not normalized: %q", profile.BaseURL)
	}
	if _, err := service.SaveAPIProfile(APIProfileInput{
		ID: profile.ID, Name: profile.Name, Provider: "custom", Models: profile.Models, BaseURL: api.URL + "/different",
	}); err == nil {
		t.Fatal("an edited endpoint accepted the previous key")
	}
	wanted.Inline = config.APISelection{ProfileID: profile.ID, Model: "custom-model"}
	if _, err := service.SaveAPISelections(wanted); err != nil {
		t.Fatal(err)
	}
	service = newService()
	if got := service.GetAPISettings().Selections; got != wanted {
		t.Fatalf("custom endpoint selection changed on restart: %+v", got)
	}
	if _, err := service.SendInlineQuestion(context.Background(), bookPath, inline.ID, "using custom endpoint"); err != nil {
		t.Fatal(err)
	}
	req := <-requests
	if req.path != "/custom/v1/chat/completions" || req.Model != "custom-model" || req.key != "Bearer custom-key" ||
		len(req.Messages) != 6 || req.Messages[3].Content != "inline follow-up" {
		t.Fatalf("custom endpoint did not receive the restored conversation; path=%s model=%s", req.path, req.Model)
	}
	// Simulate publication by a sync batch, bypassing the settings editor.
	incoming := service.config.ReadAPISettings()
	incoming.Sidebar, incoming.Inline = incoming.Inline, incoming.Sidebar
	for i := range incoming.Profiles {
		incoming.Profiles[i].APIKey = "replacement-test-key"
	}
	if err := storage.WriteJSON(providerPath, incoming); err != nil {
		t.Fatal(err)
	}
	before, err := database.CurrentVersion(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := ApplySyncedAPI(service); err != nil {
		t.Fatal(err)
	}
	after, err := database.CurrentVersion(t.Context())
	if err != nil || before != after {
		t.Fatal("reload wrote another change", err)
	}
	if got := service.GetAPISettings().Selections; got.Sidebar != incoming.Sidebar || got.Inline != incoming.Inline {
		t.Fatal("stale settings view")
	}
	sendBoth(service, "after sync", incoming.Sidebar.Model, "replacement-test-key", incoming.Inline.Model, "replacement-test-key", false)
}

func TestCustomProfilesAllowSameEndpointWithDifferentKeys(t *testing.T) {
	dir, _ := legacyAPIConfig(t)
	cfg, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	type observedRequest struct{ key, model string }
	requests := make(chan observedRequest, 4)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request openai.ChatCompletionRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		requests <- observedRequest{key: r.Header.Get("Authorization"), model: request.Model}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"mock answer"}}]}`)
	}))
	defer api.Close()
	service := newChatService(cfg, llmkit.NewClient)
	first, err := service.SaveAPIProfile(APIProfileInput{
		Name: "Personal", Provider: "custom", BaseURL: api.URL + "/v1", APIKey: "personal-key", Models: []string{"personal-model"},
	})
	if err != nil {
		t.Fatal(err)
	}
	second, err := service.SaveAPIProfile(APIProfileInput{
		Name: "Work", Provider: "custom", BaseURL: api.URL + "/v1", APIKey: "work-key", Models: []string{"work-model"},
	})
	if err != nil {
		t.Fatalf("same custom endpoint with a different key was rejected: %v", err)
	}
	selections := APISelections{
		Sidebar: config.APISelection{ProfileID: first.Profiles[0].ID, Model: "personal-model"},
		Inline:  config.APISelection{ProfileID: second.Profiles[1].ID, Model: "work-model"},
	}
	if _, err := service.SaveAPISelections(selections); err != nil {
		t.Fatal(err)
	}
	bookPath := filepath.Join(dir, "paper.pdf")
	if err := os.WriteFile(bookPath, []byte("example PDF"), 0600); err != nil {
		t.Fatal(err)
	}
	session, err := service.CreateSession(chatScopeBook, bookPath, "Custom profile test")
	if err != nil {
		t.Fatal(err)
	}
	inline, err := service.CreateInlineConversation(bookPath, InlineAnchor{PageNum: 1, X: 0.4, Y: 0.5, Quote: "excerpt"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.SendMessageInSession(chatScopeBook, bookPath, session.SessionID, "personal request", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := service.SendInlineQuestion(context.Background(), bookPath, inline.ID, "work request"); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for range 2 {
		request := <-requests
		got[request.model] = request.key
	}
	if got["personal-model"] != "Bearer personal-key" || got["work-model"] != "Bearer work-key" {
		t.Fatalf("profiles did not retain independent credentials: %v", got)
	}
	reloaded, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	profiles := reloaded.ReadAPISettings().Profiles
	if len(profiles) != 2 || profiles[0].BaseURL != profiles[1].BaseURL || profiles[0].APIKey == profiles[1].APIKey {
		t.Fatalf("same-endpoint profiles were not persisted independently: %+v", profiles)
	}
}

func TestLegacySingleAPIKeyMigratesToBothEntrances(t *testing.T) {
	_, path := legacyAPIConfig(t)
	legacy := `{"api_key":"single-key","api_keys":{},"provider":"aliyun","model":"custom-qwen"}`
	if err := os.WriteFile(path, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	settings := cfg.ReadAPISettings()
	profile, exists := settings.Profile(settings.Sidebar.ProfileID)
	if !exists || settings.Inline != settings.Sidebar || settings.Sidebar.Model != "custom-qwen" || profile.APIKey != "single-key" || !reflect.DeepEqual(profile.Models, []string{"custom-qwen"}) {
		t.Fatalf("single API key not migrated: selected profile exists = %v", exists)
	}
	providerPath, _ := storage.Path("data", "providers.json")
	updated, err := os.ReadFile(providerPath)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(updated, &fields); err != nil {
		t.Fatal(err)
	}
	for _, obsolete := range []string{"api_key", "api_keys", "provider", "model"} {
		if _, found := fields[obsolete]; found {
			t.Fatalf("legacy field %q was left in providers.json", obsolete)
		}
	}
	var persisted config.APISettings
	if err := json.Unmarshal(updated, &persisted); err != nil {
		t.Fatal(err)
	}
	if persisted.Version != 2 || !reflect.DeepEqual(settings, persisted) {
		t.Fatal("migrated key or model choices were not written to providers.json")
	}
	reopened, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(reopened.ReadAPISettings(), persisted) {
		t.Fatal("reopened config did not restore the migrated key and model choices")
	}

}

// Verify the platform's configuration resolution before reading or writing fixtures.
func isolatedAPIConfig(t *testing.T) (string, string) {
	t.Helper()
	dir, path := legacyAPIConfig(t)
	if err := config.InitializeStorage(); err != nil {
		t.Fatal(err)
	}
	return dir, path
}

func legacyAPIConfig(t *testing.T) (dir, path string) {
	t.Helper()
	dir = t.TempDir()
	t.Cleanup(func() { database.Close() })
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Chdir(dir)

	path = filepath.Join(dir, "config.json")
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		expected := dir
		if runtime.GOOS == "darwin" {
			expected = filepath.Join(dir, "Library", "Application Support")
		}
		resolved, err := os.UserConfigDir()
		if err != nil || resolved != expected {
			t.Fatalf("refusing to use a non-test config directory: %q, %v", resolved, err)
		}
		path = filepath.Join(expected, "hreader", "config.json")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	return dir, path
}

func TestMigrationPreservesSelectedModelWithoutKey(t *testing.T) {
	_, path := legacyAPIConfig(t)
	legacy := `{"api_keys":{"deepseek":"other-key"},"provider":"aliyun","model":"saved-custom-model"}`
	if err := os.WriteFile(path, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	settings := cfg.ReadAPISettings()
	if settings.Sidebar.ProfileID != "" || settings.Inline.ProfileID != "" {
		t.Fatal("migration activated a different provider")
	}
	profile, exists := settings.Profile("legacy-aliyun")
	if !exists || !reflect.DeepEqual(profile.Models, []string{"saved-custom-model"}) || profile.APIKey != "" {
		t.Fatal("migration lost the model selected before a key was configured")
	}
}

// TestListAPIModels covers discovery before a profile has been saved.
func TestListAPIModels(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/custom/v1/models" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Header.Get("Authorization") != "Bearer synthetic-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, `{"data":[{"id":"qa-z"},{"id":"qa-a"},{"id":"qa-z"},{"id":""}]}`)
	}))
	defer api.Close()

	service := &ChatService{newClient: llmkit.NewClient}
	input := APIProfileInput{
		Provider: "custom", BaseURL: api.URL + "/custom/v1/chat/completions", APIKey: "synthetic-key",
	}
	models, err := service.ListAPIModels(context.Background(), input)
	if err != nil || !slices.Equal(models, []string{"qa-a", "qa-z"}) {
		t.Fatalf("unexpected result: %v, %v", models, err)
	}

	input.APIKey = "invalid-key"
	if _, err := service.ListAPIModels(context.Background(), input); err == nil {
		t.Fatal("discovery accepted rejected credentials")
	}
}

func TestReasoningSettingsAreValidatedAndPersisted(t *testing.T) {
	dir, path := legacyAPIConfig(t)
	if err := os.WriteFile(path, []byte(`{"api":{"version":2,"profiles":[
		{"id":"openai","name":"OpenAI","provider":"openai","api_key":"key","models":["gpt-5.2","gpt-4o-mini"]},
		{"id":"deepseek","name":"DeepSeek","provider":"deepseek","api_key":"key","models":["deepseek-flash"]}
	]}}`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	const providerError = "this model rejects reasoning_effort"
	efforts := make(chan string, 8)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request openai.ChatCompletionRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		efforts <- request.ReasoningEffort
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprintf(w, `{"error":{"message":%q,"code":"unsupported_parameter"}}`, providerError)
	}))
	defer api.Close()
	newClient := func(cfg llmkit.Config) (*llmkit.Client, error) {
		cfg.BaseURL = api.URL
		return llmkit.NewClient(cfg)
	}
	service := newChatService(cfg, newClient)
	settings := service.GetAPISettings()
	openAIProfile := settings.Profiles[0]
	if openAIProfile.ReasoningLevels["gpt-5.2"]["high"] != "high" ||
		len(openAIProfile.ReasoningLevels["gpt-4o-mini"]) != 0 {
		t.Fatalf("unexpected model mapping: %+v", openAIProfile.ReasoningLevels)
	}
	for _, invalid := range []config.APISelection{
		{ProfileID: openAIProfile.ID, Model: "gpt-5.2", ReasoningLevel: "turbo"},
	} {
		if _, err := service.SaveAPISelections(APISelections{Sidebar: invalid}); err == nil {
			t.Fatalf("accepted invalid selection: %+v", invalid)
		}
	}
	saved, err := service.SaveAPISelections(APISelections{
		Sidebar: config.APISelection{ProfileID: openAIProfile.ID, Model: "gpt-4o-mini", ReasoningLevel: "high"},
		Inline:  config.APISelection{ProfileID: settings.Profiles[1].ID, Model: "deepseek-flash", ReasoningLevel: "medium"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if saved.Selections.Sidebar.ReasoningLevel != "high" || saved.Selections.Inline.ReasoningLevel != "medium" {
		t.Fatalf("reasoning settings were not saved: %+v", saved.Selections)
	}
	reloaded, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	service = newChatService(reloaded, newClient)
	restored := service.GetAPISettings().Selections
	if restored.Sidebar.ReasoningLevel != "high" || restored.Inline.ReasoningLevel != "medium" {
		t.Fatalf("reasoning settings were not restored: %+v", restored)
	}
	bookPath := filepath.Join(dir, "reasoning.pdf")
	if err := os.WriteFile(bookPath, []byte("example PDF"), 0600); err != nil {
		t.Fatal(err)
	}
	sidebar, err := service.CreateSession(chatScopeBook, bookPath, "Reasoning")
	if err != nil {
		t.Fatal(err)
	}
	inline, err := service.CreateInlineConversation(bookPath, InlineAnchor{PageNum: 1, X: 0.4, Y: 0.5, Quote: "excerpt"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.SendMessageInSession(chatScopeBook, bookPath, sidebar.SessionID, "sidebar question", nil); err == nil ||
		!strings.Contains(err.Error(), providerError) {
		t.Fatalf("sidebar did not return the provider error: %v", err)
	}
	if _, err := service.sendInlineQuestionWithPDF(context.Background(), bookPath, inline.ID, "inline question", nil, func(streamChunk) {}, nil); err == nil ||
		!strings.Contains(err.Error(), providerError) {
		t.Fatalf("inline did not return the provider error: %v", err)
	}
	if len(efforts) != 2 {
		t.Fatalf("expected one request per route, got %d", len(efforts))
	}
	if sidebar, inline := <-efforts, <-efforts; sidebar != "high" || inline != "medium" {
		t.Fatalf("incorrect request levels: sidebar=%q inline=%q", sidebar, inline)
	}
	if got := service.GetAPISettings().Selections; got != restored {
		t.Fatalf("provider error changed the saved selections: %+v", got)
	}
}

func TestDeleteAPIProfile(t *testing.T) {
	legacyAPIConfig(t)
	cfg, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	service := newChatService(cfg, llmkit.NewClient)
	add := func(name string) config.APISelection {
		t.Helper()
		view, err := service.SaveAPIProfile(APIProfileInput{
			Name: name, Provider: "aliyun", APIKey: name, Models: []string{"vendor/model"},
		})
		if err != nil {
			t.Fatal(err)
		}
		return config.APISelection{ProfileID: view.Profiles[len(view.Profiles)-1].ID, Model: "vendor/model", OutputLimit: 128}
	}
	first, second := add("first"), add("second")
	if _, err := service.SaveAPISelections(APISelections{Sidebar: first, Inline: second}); err != nil {
		t.Fatal(err)
	}
	view, err := service.DeleteAPIProfile(first.ProfileID)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Profiles) != 1 || view.Selections != (APISelections{Inline: second}) ||
		service.sidebar.client != nil || service.inline.client == nil ||
		len(view.Preferences) != 1 || view.Preferences["inline/"+second.ProfileID+"/"+second.Model] != second {
		t.Fatalf("unexpected settings after deletion: %+v", view)
	}
	if _, err := service.DeleteAPIProfile(first.ProfileID); err == nil {
		t.Fatal("accepted stale profile ID")
	}
	if _, err := service.SaveAPISelections(APISelections{Sidebar: second, Inline: second}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.DeleteAPIProfile(second.ProfileID); err != nil {
		t.Fatal(err)
	}
	reloaded, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	got := reloaded.ReadAPISettings()
	if len(got.Profiles) != 0 || len(got.Preferences) != 0 || got.Sidebar != (config.APISelection{}) ||
		got.Inline != (config.APISelection{}) || service.sidebar.client != nil || service.inline.client != nil {
		t.Fatal("last profile or its routes survived deletion")
	}
}
