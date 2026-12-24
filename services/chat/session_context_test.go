package chat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"hreader/llmkit"
)

func TestSidebarContextAllowsCustomLimitsWithinKnownModelCapacity(t *testing.T) {
	routes := []struct {
		config llmkit.Config
		max    int
		large  bool
	}{
		{llmkit.Config{Provider: llmkit.ProviderDeepSeek, Model: "deepseek-flash"}, 1_048_576, true},
		{llmkit.Config{Provider: llmkit.ProviderOpenAI, Model: "gpt-4o-mini"}, 128_000, true},
		{llmkit.Config{Provider: llmkit.ProviderOpenAI, Model: "gpt-4o-mini", BaseURL: "https://example.test/v1"}, customSidebarBudget, true},
		{llmkit.Config{Provider: llmkit.ProviderOpenAI, Model: "custom-model", BaseURL: "https://example.test/v1"}, customSidebarBudget, true},
		{llmkit.Config{Provider: llmkit.ProviderDeepSeek, Model: "custom-model", BaseURL: "https://example.test/v1"}, customSidebarBudget, true},
		{llmkit.Config{Provider: llmkit.ProviderOpenAI, Model: "unknown-model"}, customSidebarBudget, true},
	}
	for _, tc := range routes {
		route := apiRoute{config: tc.config}
		maximum := maximumSidebarBudget(route)
		if maximum != tc.max {
			t.Fatalf("%+v: got maximum %d, want %d", tc.config, maximum, tc.max)
		}
		const custom = sidebarOutputReserve + 7001
		if got := effectiveSidebarBudget(route, custom); got != custom {
			t.Fatalf("custom limit changed from %d to %d", custom, got)
		}
		for _, invalid := range []int{minimumSidebarBudget - 1, maximum + 1} {
			if got := effectiveSidebarBudget(route, invalid); got != min(defaultSidebarBudget, maximum) {
				t.Fatalf("invalid total %d should fall back to default, got %d", invalid, got)
			}
		}
		if slices.Contains(sidebarBudgets(maximum, sidebarOutputReserve), sidebarOutputReserve+65_536) != tc.large {
			t.Fatalf("unexpected 64K input preset for %+v", tc.config)
		}
	}
}

func TestCustomProviderContextSupportsLargeLimitsAndPersistence(t *testing.T) {
	isolatedAPIConfig(t)
	service := &ChatService{sidebar: apiRoute{config: llmkit.Config{
		Provider: llmkit.ProviderOpenAI, BaseURL: "https://example.test/v1", Model: "custom-model",
	}}}
	session, err := service.CreateSession("library", "", "Large context")
	if err != nil {
		t.Fatal(err)
	}
	scope, err := service.resolveScope("library", "")
	if err != nil {
		t.Fatal(err)
	}
	stored, err := service.loadStoredSession(scope, session.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if got := service.sessionContext(stored); got.InputLimit != 262_144 || got.MaxInputLimit != 1_048_576 {
		t.Fatalf("unexpected default or maximum: %+v", got)
	}
	for _, input := range []int{65_536, 131_072, 262_144, 524_288, 1_048_576, 200_000} {
		got, err := service.SetSessionContextBudget("library", "", session.SessionID, input+sidebarOutputReserve)
		if err != nil || got.InputLimit != input {
			t.Fatalf("set input limit %d: %+v, %v", input, got, err)
		}
		restarted := &ChatService{sidebar: service.sidebar}
		restored, err := restarted.loadStoredSession(scope, session.SessionID)
		if err != nil {
			t.Fatal(err)
		}
		if got := restarted.sessionContext(restored).InputLimit; got != input {
			t.Fatalf("restored limit %d, want %d", got, input)
		}
	}
	if !slices.Contains(sidebarBudgets(customSidebarBudget, sidebarOutputReserve), customSidebarBudget) {
		t.Fatal("1M input preset missing")
	}
	if _, err := service.SetSessionContextBudget("library", "", session.SessionID, customSidebarBudget+1); err == nil {
		t.Fatal("accepted input beyond custom maximum")
	}
}

func TestSessionPreviewUsesSavedHistoryAndCurrentPDFWithoutWriting(t *testing.T) {
	dir, _ := isolatedAPIConfig(t)
	path := filepath.Join(dir, "preview.pdf")
	if err := os.WriteFile(path, []byte("test document"), 0600); err != nil {
		t.Fatal(err)
	}
	service := &ChatService{}
	summary, err := service.CreateSession("book", path, "Preview")
	if err != nil {
		t.Fatal(err)
	}
	scope, err := service.resolveScope("book", path)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := service.loadStoredSession(scope, summary.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	var turns []map[string]any
	for i := 0; i < 8; i++ {
		turns = append(turns, map[string]any{"user": map[string]string{"role": "user", "content": strings.Repeat("q", 4000)}, "assistant": map[string]string{"role": "assistant", "content": strings.Repeat("a", 4000)}})
	}
	state, _ := json.Marshal(map[string]any{"turns": turns})
	stored.LLMStateJSON = string(state)
	stored.ContextBudget = 16384
	if err := service.persistSession(scope, stored); err != nil {
		t.Fatal(err)
	}
	var before json.RawMessage
	if err := scope.session(summary.SessionID).Load(&before); err != nil {
		t.Fatal(err)
	}
	plain, err := service.PreviewSessionQuestion("book", path, summary.SessionID, "continue", 0, nil)
	if err != nil || !plain.WillCompact || plain.InputTooLarge {
		t.Fatalf("plain preview: %+v %v", plain, err)
	}
	pdf, err := service.PreviewSessionQuestion("book", path, summary.SessionID, "continue", 1, &PDFQuestion{
		DocumentID: "doc", PageCount: 2, Tools: true, Initial: []PDFSource{{PDFRegion: PDFRegion{Page: 1, Part: "right"}, Text: "Selected page text"}},
	})
	if err != nil || !pdf.WillCompact || pdf.InputTokens <= plain.InputTokens+1536 {
		t.Fatalf("PDF preview: %+v %v", pdf, err)
	}
	var after json.RawMessage
	if err := scope.session(summary.SessionID).Load(&after); err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatal("preview modified saved conversation")
	}
}

func TestEmptySessionPreviewDoesNotInventImageQuestion(t *testing.T) {
	dir, _ := isolatedAPIConfig(t)
	path := filepath.Join(dir, "empty-preview.pdf")
	if err := os.WriteFile(path, []byte("test document"), 0600); err != nil {
		t.Fatal(err)
	}
	service := &ChatService{}
	session, err := service.CreateSession("book", path, "Empty preview")
	if err != nil {
		t.Fatal(err)
	}
	for _, pdf := range []*PDFQuestion{nil, {DocumentID: "doc", PageCount: 2, Tools: true}} {
		preview := func(text string, images int) int {
			t.Helper()
			result, err := service.PreviewSessionQuestion("book", path, session.SessionID, text, images, pdf)
			if err != nil || result.InputTooLarge {
				t.Fatalf("preview %q with %d images: %+v %v", text, images, result, err)
			}
			return result.InputTokens
		}
		empty := preview("", 0)
		if got := preview("  \n", 0); got != empty {
			t.Fatalf("whitespace changed empty estimate: %d != %d", got, empty)
		}
		previous := empty
		for _, text := range []string{"你", "你好", "你好啊"} {
			got := preview(text, 0)
			if got <= previous {
				t.Fatalf("typing %q reduced or froze estimate: %d <= %d", text, got, previous)
			}
			previous = got
		}
		if got := preview("请解释图片", 0); got != empty+5 {
			t.Fatalf("empty preview must omit the five-character image question: %d vs %d", got, empty)
		}
		if preview("", 1) != preview("请解释图片", 1) {
			t.Fatal("image-only preview must preserve the actual default image question")
		}
	}
}

func TestSidebarDefaultInputLimitIs256K(t *testing.T) {
	service := &ChatService{}
	settings := service.sessionContext(&storedChatSession{})
	if settings.InputLimit != 262_144 || settings.Budget != 262_144+sidebarOutputReserve {
		t.Fatalf("unexpected default context: %+v", settings)
	}
	if !slices.Contains(settings.Budgets, settings.Budget) {
		t.Fatal("default budget is missing from selectable presets")
	}
	// A previously chosen limit remains a per-session preference.
	settings = service.sessionContext(&storedChatSession{ContextBudget: 12_288 + sidebarOutputReserve})
	if settings.InputLimit != 12_288 {
		t.Fatalf("saved input limit changed: %+v", settings)
	}
}

func TestSelectionPreviewMatchesPreparedUserMessage(t *testing.T) {
	dir, _ := isolatedAPIConfig(t)
	path := filepath.Join(dir, "selection-preview.pdf")
	if err := os.WriteFile(path, []byte("test document"), 0600); err != nil {
		t.Fatal(err)
	}
	service := &ChatService{}
	session, err := service.CreateSession("book", path, "Selection preview")
	if err != nil {
		t.Fatal(err)
	}
	for _, tools := range []bool{true, false} {
		request := multipleSelectionQuestion()
		request.BookPath, request.Tools = path, tools
		request.Initial = []PDFSource{{PDFRegion: PDFRegion{Page: 5}, Text: strings.Repeat("UNREQUESTED", 1000)}}
		preview, err := service.PreviewSessionQuestion("book", path, session.SessionID, request.Message, 0, &request)
		if err != nil {
			t.Fatal(err)
		}
		conv := (&llmkit.Client{}).NewBudgetConversation()
		configureConversationBudget(conv, apiRoute{}, defaultSidebarBudget)
		conv.SetContextBudget(effectiveSidebarBudget(service.sidebar, 0), sidebarProtectedRounds)
		conv.SetSystemPrompt(pdfSystemPrompt(defaultSidebarPrompt, request))
		conv.AddText(pdfSelectionMessage(request))
		evidence, _, _ := preparePDFQuestion(request)
		options := pdfStreamOptions(request, evidence)
		expected, err := conv.PreviewInput(&options)
		if err != nil || preview.InputTokens != expected.InputTokens {
			t.Fatalf("selection preview differs from send: %+v vs %+v (%v)", preview, expected, err)
		}
		request.Proactive = true
		proactive, err := service.PreviewSessionQuestion("book", path, session.SessionID, request.Message, 0, &request)
		if err != nil || (tools && proactive.InputTokens <= preview.InputTokens) ||
			(!tools && proactive.InputTokens != preview.InputTokens) {
			t.Fatalf("unexpected estimate with proactive reading (tools=%v): %+v vs %+v (%v)", tools, proactive, preview, err)
		}
		request.Proactive = false
		request.Initial = nil
		withoutPage, err := service.PreviewSessionQuestion("book", path, session.SessionID, request.Message, 0, &request)
		if err != nil || withoutPage.InputTokens != preview.InputTokens {
			t.Fatal("pre-read page text affected selection estimate", err)
		}
		request.Anchors = request.Anchors[:1]
		one, err := service.PreviewSessionQuestion("book", path, session.SessionID, request.Message, 0, &request)
		if err != nil || one.InputTokens >= preview.InputTokens {
			t.Fatal("additional selection missing from estimate", err)
		}
		request.Anchors = nil
		request.Anchor = nil
		plain, err := service.PreviewSessionQuestion("book", path, session.SessionID, request.Message, 0, &request)
		if err != nil || plain.InputTokens >= preview.InputTokens {
			t.Fatal("selection and appended guidance are missing from estimate", err)
		}
	}
}

func TestPDFPreviewCountsScreenshotCoordinates(t *testing.T) {
	isolatedAPIConfig(t)
	service := &ChatService{}
	session, err := service.CreateSession("library", "", "")
	if err != nil {
		t.Fatal(err)
	}
	request := PDFQuestion{DocumentID: "doc", PageCount: 2}
	withoutCoords, err := service.PreviewSessionQuestion("library", "", session.SessionID, "", 2, &request)
	if err != nil {
		t.Fatal(err)
	}
	request.ImageRegions = []PDFScreenshotRegion{{ImageIndex: 2, Page: 2, RectPercent: []float64{10, 20, 40, 60}}}
	withCoords, err := service.PreviewSessionQuestion("library", "", session.SessionID, "", 2, &request)
	if err != nil || withCoords.InputTokens <= withoutCoords.InputTokens {
		t.Fatalf("preview omitted screenshot metadata: with %+v, without %+v, err=%v", withCoords, withoutCoords, err)
	}
	if _, err := service.PreviewSessionQuestion("library", "", session.SessionID, "", 1, &request); err == nil {
		t.Fatal("preview accepted a screenshot region without its corresponding image")
	}
}
