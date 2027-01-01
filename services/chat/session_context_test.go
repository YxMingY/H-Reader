package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hreader/llmkit"
)

func TestSidebarContextReportsModelCapacity(t *testing.T) {
	routes := []struct {
		config llmkit.Config
		max    int
	}{
		{llmkit.Config{Provider: llmkit.ProviderDeepSeek, Model: "deepseek-flash"}, 1_048_576},
		{llmkit.Config{Provider: llmkit.ProviderOpenAI, Model: "gpt-4o-mini"}, 128_000},
		{llmkit.Config{Provider: llmkit.ProviderOpenAI, Model: "gpt-4o-mini", BaseURL: "https://example.test/v1"}, customSidebarBudget},
		{llmkit.Config{Provider: llmkit.ProviderOpenAI, Model: "custom-model", BaseURL: "https://example.test/v1"}, customSidebarBudget},
		{llmkit.Config{Provider: llmkit.ProviderDeepSeek, Model: "custom-model", BaseURL: "https://example.test/v1"}, customSidebarBudget},
		{llmkit.Config{Provider: llmkit.ProviderOpenAI, Model: "unknown-model"}, customSidebarBudget},
	}
	for _, tc := range routes {
		route := apiRoute{config: tc.config}
		maximum := maximumSidebarBudget(route)
		if maximum != tc.max {
			t.Fatalf("%+v: got maximum %d, want %d", tc.config, maximum, tc.max)
		}
		service := &ChatService{sidebar: route}
		wantCapacity := maximum
		if maximum == customSidebarBudget {
			wantCapacity = 0
		}
		if got := service.sessionContext().ModelCapacity; got != wantCapacity {
			t.Fatalf("model capacity %d, want %d", got, wantCapacity)
		}
	}
}

func TestCustomProviderContextSupportsLargeLimits(t *testing.T) {
	service := &ChatService{}
	for _, input := range []int{65_536, 131_072, 262_144, 524_288, 1_048_576, 200_000} {
		service.sidebar.input = input
		if got := service.sessionContext().InputLimit; got != input {
			t.Fatalf("model input limit %d, want %d", got, input)
		}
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
		id := fmt.Sprintf("node%d", i)
		stored.Messages = append(stored.Messages, ChatMessageRecord{NodeID: id, ParentID: stored.StateTip, Role: "user", Content: strings.Repeat("q", 4000)}, ChatMessageRecord{NodeID: id, ParentID: stored.StateTip, Role: "assistant", Content: strings.Repeat("a", 4000)})
		stored.StateTip = id
		turns = append(turns, map[string]any{"user": map[string]string{"role": "user", "content": strings.Repeat("q", 4000)}, "assistant": map[string]string{"role": "assistant", "content": strings.Repeat("a", 4000)}})
	}
	state, _ := json.Marshal(map[string]any{"turns": turns})
	stored.LLMStateJSON = string(state)
	service.sidebar.input = 12_288
	stored.ContextBudget = 1_048_576 + sidebarOutputReserve
	stored.ContextOutputReserve = sidebarOutputReserve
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

func TestSidebarDefaultInputHasNoAppLimit(t *testing.T) {
	service := &ChatService{}
	settings := service.sessionContext()
	if !settings.Unlimited || settings.OutputLimit != 32_768 {
		t.Fatalf("unexpected default context: %+v", settings)
	}

}

func TestSidebarOutputReserve(t *testing.T) {
	for _, tc := range []struct {
		level   string
		reserve int
	}{
		{"", 32768}, {"low", 32768}, {"medium", 32768}, {"high", 32768},
	} {
		cfg := llmkit.Config{Provider: llmkit.ProviderOpenAI, APIKey: "test", Model: "gpt-5.2", ReasoningLevel: tc.level}
		client, err := llmkit.NewClient(cfg)
		if err != nil {
			t.Fatal(err)
		}
		service := &ChatService{sidebar: apiRoute{config: cfg, client: client}}
		if got := service.sessionContext(); got.OutputLimit != tc.reserve || !got.Unlimited {
			t.Fatalf("%q: unexpected context %+v", tc.level, got)
		}
	}
}

func TestSidebarRequestsUseExpandedOutputLimit(t *testing.T) {
	dir, _ := isolatedAPIConfig(t)
	path := filepath.Join(dir, "sample.pdf")
	if err := os.WriteFile(path, []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			MaxTokens int `json:"max_tokens"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.MaxTokens != 32768 {
			t.Errorf("sidebar output limit = %d, want 32768: %v", req.MaxTokens, err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"answer\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer api.Close()
	client, err := llmkit.NewClient(llmkit.Config{Provider: llmkit.ProviderOpenAI, APIKey: "test", Model: "test", BaseURL: api.URL})
	if err != nil {
		t.Fatal(err)
	}
	service := &ChatService{sidebar: apiRoute{client: client}}
	session, err := service.CreateSession("book", path, "Test")
	if err != nil {
		t.Fatal(err)
	}
	for _, pdf := range []bool{false, true} {
		q := PDFQuestion{SessionID: session.SessionID, Message: "question"}
		if pdf {
			q.BookPath, q.DocumentID, q.PageCount, q.Tools = path, "doc", 1, true
		}
		done := false
		service.runSessionQuestion(context.Background(), "book", path, q, pdf, func(name string, data any) {
			if name == "chat_stream_error" {
				t.Fatal(data)
			}
			if name == "chat_done" {
				done = true
			}
		})
		if !done {
			t.Fatalf("missing answer for pdf=%v", pdf)
		}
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
		configureConversationBudget(conv, apiRoute{})
		conv.SetContextBudget(effectiveSidebarBudget(service.sidebar), sidebarProtectedRounds)
		conv.SetSystemPrompt(pdfSystemPrompt(defaultSidebarPrompt, request))
		conv.AddText(pdfSelectionMessage(request))
		evidence, _, _ := preparePDFQuestion(request)
		options := pdfStreamOptions(request, evidence)
		expected, err := conv.PreviewInput(&options)
		if err != nil || preview.InputTokens != expected.InputTokens {
			t.Fatalf("selection preview differs from send: %+v vs %+v (%v)", preview, expected, err)
		}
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

func TestHistoricalSessionUsesCurrentModelLimits(t *testing.T) {
	isolatedAPIConfig(t)
	svc := &ChatService{sidebar: apiRoute{output: 50000}}
	session, err := svc.CreateSession("library", "", "limits")
	if err != nil {
		t.Fatal(err)
	}
	id := session.SessionID
	scope, err := svc.resolveScope("library", "")
	if err != nil {
		t.Fatal(err)
	}
	saved, err := svc.loadStoredSession(scope, id)
	if err != nil {
		t.Fatal(err)
	}
	saved.ContextBudget, saved.ContextOutputReserve, saved.OutputOverride = 20480, 8192, 8192
	if err := svc.persistSession(scope, saved); err != nil {
		t.Fatal(err)
	}
	for _, input := range []int{65536, 131072} {
		svc.sidebar.input = input
		detail, err := svc.LoadSessionPath("library", "", id, "")
		if err != nil {
			t.Fatal(err)
		}
		if got := detail.Context; got.InputLimit != input || got.OutputLimit != 50000 {
			t.Fatalf("legacy session ignored model limits: %+v", got)
		}
	}
}
