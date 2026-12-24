package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"hreader/llmkit"

	openai "github.com/sashabaranov/go-openai"
)

func TestPDFReferenceCanBeRecalledAndReadAfterSummaryAndReload(t *testing.T) {
	locations := newPDFLocations("document")
	evidence, saved := locations.addSources([]PDFSource{{
		PDFRegion: PDFRegion{Page: 6, Rects: [][4]float64{{50, 100, 250, 112}}, Part: "left"}, Text: "Original selected paragraph",
	}}, 0, 3000)
	var summarySawRef, recalledRef, readRef bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req openai.ChatCompletionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		if !req.Stream {
			summarySawRef = strings.Contains(req.Messages[1].Content, saved[0].Ref)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"Earlier discussion about the PDF."}}]}`)
			return
		}
		if !strings.Contains(req.Messages[0].Content, "Paper.pdf") || !strings.Contains(req.Messages[0].Content, "无须用户上传") {
			t.Error("PDF instructions lost during summary, reload or tool execution")
		}
		message := openai.ChatCompletionMessage{Content: "Answer"}
		for _, input := range req.Messages {
			if input.Role == "user" && input.Content == "Restore the original selected paragraph" {
				message = openai.ChatCompletionMessage{ToolCalls: []openai.ToolCall{{ID: "recall", Type: "function", Function: openai.FunctionCall{
					Name: "recall_tool_history", Arguments: `{"turn":1}`,
				}}}}
			}
			if input.ToolCallID == "recall" {
				recalledRef = strings.Contains(input.Content, saved[0].Ref)
				message = openai.ChatCompletionMessage{ToolCalls: []openai.ToolCall{{ID: "read", Type: "function", Function: openai.FunctionCall{
					Name: "read_pdf_half", Arguments: `{"page":6,"part":"left"}`,
				}}}}
			}
			if input.ToolCallID == "read" {
				message = openai.ChatCompletionMessage{Content: "Restored original paragraph"}
			}
		}
		delta, _ := json.Marshal(message)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":%s}]}\n\ndata: [DONE]\n\n", delta)
	}))
	defer server.Close()
	client, err := llmkit.NewClient(llmkit.Config{APIKey: "test", Model: "test", BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	conv := client.NewBudgetConversation()
	conv.SetSystemPrompt(pdfSystemPrompt(defaultSidebarPrompt, PDFQuestion{BookPath: "/test/Paper.pdf", DocumentID: "document", PageCount: 9, Tools: true}))
	conv.SetContextBudget(16000, 4)
	conv.SetMaxTokens(300)
	for i := 0; i < 5; i++ {
		conv.AddText(fmt.Sprintf("Question %d", i))
		options := llmkit.ToolStreamOptions{}
		if i == 0 {
			options.Evidence = evidence
		}
		if err := conv.SendToolStream(context.Background(), options, func(string) error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	changed, err := conv.CompactHistory(context.Background())
	if err != nil || !changed || !summarySawRef {
		t.Fatalf("summary did not cover the original selection: %v %v", changed, err)
	}
	state, err := conv.ExportJSON()
	if err != nil {
		t.Fatal(err)
	}
	conv = client.NewBudgetConversation()
	if err := conv.ImportJSON(state); err != nil {
		t.Fatal(err)
	}
	conv.SetContextBudget(16000, 4)
	registry := make(llmkit.ToolRegistry)
	if err := registry.Register(llmkit.Tool{Name: "read_pdf_half", Parameters: json.RawMessage(`{"type":"object"}`),
		Run: func(_ context.Context, args json.RawMessage) (llmkit.ToolResult, error) {
			var request struct {
				Page int
				Part string `json:"part"`
			}
			err := json.Unmarshal(args, &request)
			readRef = err == nil && request.Page == 6 && request.Part == saved[0].Part
			return llmkit.ToolResult{Text: "Original selected paragraph"}, err
		},
	}); err != nil {
		t.Fatal(err)
	}
	conv.AddText("Restore the original selected paragraph")
	if err := conv.SendToolStream(context.Background(), llmkit.ToolStreamOptions{Registry: registry, Allowed: []string{"read_pdf_half"}, RecallHistory: true, MaxCalls: 2}, func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if !recalledRef || !readRef {
		t.Fatalf("recall=%v, read=%v", recalledRef, readRef)
	}
}

func TestPDFCitationLocationSurvivesSessionSave(t *testing.T) {
	locations := newPDFLocations("document-A")
	offset := 0
	initial := PDFSource{PDFRegion: PDFRegion{Page: 2, Rects: [][4]float64{{50, 100, 250, 112}}, Offset: &offset, Part: "left", Layout: "left-right"},
		Text: "Selected paragraph"}
	text, sources := locations.addSources([]PDFSource{initial}, 0, 3000)
	if !strings.Contains(text, sources[0].Ref) || sources[0].Text != "" {
		t.Fatal("citation lost or text duplicated")
	}
	isolatedAPIConfig(t)
	session := (&chatScopeMeta{}).session("citation")
	if err := session.Save(storedChatSession{SessionID: "citation", Messages: []ChatMessageRecord{{Role: "assistant", PDFSources: sources}}}); err != nil {
		t.Fatal(err)
	}
	var restoredSession storedChatSession
	if err := session.Load(&restoredSession); err != nil {
		t.Fatal(err)
	}
	messages := restoredSession.Messages
	source := messages[0].PDFSources[0]
	if source.Page != 2 || source.Part != "left" || source.Ref != sources[0].Ref || source.DocumentID != "document-A" {
		t.Fatalf("citation location lost: %+v", source)
	}
	restored := newPDFLocations("document-A").remember(PDFLocation{PDFRegion: source.PDFRegion})
	other := newPDFLocations("document-B").remember(PDFLocation{PDFRegion: source.PDFRegion})
	if restored.Ref != source.Ref || other.Ref == source.Ref {
		t.Fatal("citation identity is unstable or crosses documents")
	}
}

func TestPDFContextLimitsWholeSourcesAndExposesContinuation(t *testing.T) {
	locations := newPDFLocations("document")
	var input []PDFSource
	for i := 0; i < 5; i++ {
		input = append(input, PDFSource{PDFRegion: PDFRegion{Page: i + 1, Rects: [][4]float64{{1, 2, 3, 4}}}, Text: strings.Repeat("文", 800)})
	}
	text, saved := locations.addSources(input, 3, 3000)
	if len(saved) != 3 || saved[0].ID != "S4" || !saved[2].Truncated || saved[2].After.Page != 4 {
		t.Fatalf("bad truncation: %+v", saved)
	}
	var decoded struct{ Sources []pdfContextExcerpt }
	if err := json.Unmarshal([]byte(text), &decoded); err != nil {
		t.Fatal(err)
	}
	if len([]rune(decoded.Sources[0].Text)) != 800 || decoded.Sources[2].AfterRef == "" {
		t.Fatal("source was silently cut or continuation lost")
	}
}

func TestPDFToolsUseSharedConfiguration(t *testing.T) {
	options := pdfStreamOptions(PDFQuestion{Tools: true}, "")
	if options.MaxCalls != 50 || !options.RecallHistory ||
		!slices.Equal(options.Allowed, []string{"search_pdf", "read_pdf_half", "get_pdf_outline", "read_pdf_pages"}) {
		t.Fatalf("unexpected tool configuration: %+v", options)
	}
	if status := pdfToolStatus(llmkit.ToolStreamProgress{Phase: llmkit.ToolStreamFinalizing}); status != "正在整理回答" {
		t.Fatalf("unexpected finalizing status: %s", status)
	}
	for _, name := range []string{"get_pdf_structure", "read_pdf_blocks", "read_pdf_context", "read_pdf_region"} {
		if _, exists := pdfRegistry[name]; exists {
			t.Fatalf("retired tool remains registered: %s", name)
		}
	}
	disabled := pdfStreamOptions(PDFQuestion{Vision: true}, "selected text")
	if len(disabled.Allowed) != 0 || disabled.RecallHistory || disabled.RecallImages || disabled.Evidence != "selected text" {
		t.Fatal("tools off discarded selection or enabled tools")
	}
}

func TestPDFScreenshotSchemaAndPermission(t *testing.T) {
	options := pdfStreamOptions(PDFQuestion{Tools: true, Vision: true}, "")
	if !slices.Contains(options.Allowed, "render_pdf_region") {
		t.Fatal("missing screenshot tool with permission")
	}
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(options.Registry["render_pdf_region"].Parameters, &schema); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"page", "part", "rect", "rectPercent"} {
		if _, ok := schema.Properties[field]; !ok {
			t.Fatalf("missing screenshot argument %s", field)
		}
	}
	if !strings.Contains(string(schema.Properties["part"]), `"left"`) {
		t.Fatal("missing half-page screenshot")
	}
	for _, name := range []string{"read_pdf_half", "render_pdf_region"} {
		if !json.Valid(options.Registry[name].Parameters) {
			t.Fatal("invalid tool schema")
		}
		if !strings.Contains(pdfToolStatus(llmkit.ToolStreamProgress{Phase: llmkit.ToolStreamReading, ToolName: name, Arguments: json.RawMessage(`{"page":3}`)}), "第 3 页") {
			t.Fatal("missing progress")
		}
	}
}

func TestPDFPageRangeAndContinuationPersist(t *testing.T) {
	offset, next := 6000, 12000
	locations := newPDFLocations("document")
	text, saved := locations.addSources([]PDFSource{{
		PDFRegion: PDFRegion{Page: 3, Offset: &offset, Rects: [][4]float64{{0, 0, 300, 800}}, Part: "left", Layout: "left-right"},
		Text:      strings.Repeat("文", 6000), Truncated: true, NextOffset: &next,
	}}, 0, 6000)
	var payload struct{ Sources []pdfContextExcerpt }
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		t.Fatal(err)
	}
	source := payload.Sources[0]
	if len([]rune(source.Text)) != 6000 || source.Part != "left" || source.Layout != "left-right" || *source.NextOffset != next || *source.Offset != offset {
		t.Fatal("page range or continuation was lost")
	}
	encoded, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	var restored []PDFSource
	if err := json.Unmarshal(encoded, &restored); err != nil {
		t.Fatal(err)
	}
	if restored[0].Text != "" || restored[0].Part != "left" || *restored[0].NextOffset != next {
		t.Fatal("saved metadata was lost")
	}
	text, _ = locations.addSources([]PDFSource{{PDFRegion: PDFRegion{Page: 3, Offset: &offset, Part: "left"}, Text: "abcdef"}}, 0, 3)
	if !strings.Contains(text, `"nextOffset":6003`) {
		t.Fatal("backend truncation cannot be resumed")
	}
	for _, part := range []string{"left", "right", "top", "bottom"} {
		status := pdfToolStatus(llmkit.ToolStreamProgress{Phase: llmkit.ToolStreamReading, ToolName: "read_pdf_half", Arguments: json.RawMessage(fmt.Sprintf(`{"page":3,"part":%q}`, part))})
		if !strings.Contains(status, pdfPartLabel(part)) {
			t.Fatal(status)
		}
	}
}

func TestPDFSystemPromptReflectsDocumentAndToolAvailability(t *testing.T) {
	request := PDFQuestion{BookPath: "/private/papers/论文.pdf", DocumentID: "doc-42", PageCount: 18, Tools: true}
	prompt := pdfSystemPrompt(defaultSidebarPrompt, request)
	for _, want := range []string{"论文.pdf", "doc-42", `"pageCount":18`, "无须用户上传"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("missing %q in PDF prompt", want)
		}
	}
	for _, removed := range []string{"需要查阅内容时直接调用", "不要仅因聊天中没有附件", "只有工具明确报告文档不可用"} {
		if strings.Contains(prompt, removed) {
			t.Fatalf("removed instruction remains: %q", removed)
		}
	}
	if strings.Contains(prompt, "/private/papers") {
		t.Fatal("prompt exposed full local path")
	}
	request.Tools = false
	prompt = pdfSystemPrompt(defaultSidebarPrompt, request)
	if !strings.Contains(prompt, "未启用 PDF 工具") || strings.Contains(prompt, "直接调用") {
		t.Fatal("disabled tools described as available")
	}
}

type pdfSystemPromptRecorder struct {
	system  string
	options llmkit.ToolStreamOptions
}

func (r *pdfSystemPromptRecorder) SetSystemPrompt(text string) { r.system = text }
func (r *pdfSystemPromptRecorder) SendToolStream(_ context.Context, options llmkit.ToolStreamOptions, _ llmkit.StreamCallback) error {
	r.options = options
	return nil
}

func TestSidebarPDFRequestInstallsCurrentSystemInstructions(t *testing.T) {
	service := &ChatService{}
	recorder := &pdfSystemPromptRecorder{}
	request := PDFQuestion{BookPath: "/test/First.pdf", DocumentID: "first", PageCount: 12, Tools: true}
	if _, err := service.sendPDFQuestion(context.Background(), recorder, defaultSidebarPrompt, request, func(string) error { return nil }, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(recorder.system, "First.pdf") || !strings.Contains(recorder.system, "无须用户上传") || len(recorder.options.Allowed) == 0 {
		t.Fatal("unattached PDF request did not install document access instructions and tools")
	}
	request.BookPath, request.DocumentID, request.Tools = "/test/Second.pdf", "second", false
	if _, err := service.sendPDFQuestion(context.Background(), recorder, defaultSidebarPrompt, request, func(string) error { return nil }, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(recorder.system, "First.pdf") || !strings.Contains(recorder.system, "Second.pdf") || len(recorder.options.Allowed) != 0 {
		t.Fatal("new document or tool availability retained stale instructions")
	}
}

func TestPDFSearchProvenanceSurvivesSavedSources(t *testing.T) {
	locations := newPDFLocations("doc")
	encoded, saved := locations.addSources([]PDFSource{{SourceType: "search", PDFRegion: PDFRegion{Page: 3, Part: "right"}, Text: "hit"}}, 0, 6000)
	if !strings.Contains(encoded, `"sourceType":"search"`) {
		t.Fatal("tool evidence lost search provenance")
	}
	data, err := json.Marshal(ChatMessageRecord{Role: "assistant", PDFSources: saved})
	if err != nil {
		t.Fatal(err)
	}
	var restored ChatMessageRecord
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatal(err)
	}
	if restored.PDFSources[0].SourceType != "search" || restored.PDFSources[0].Part != "right" {
		t.Fatal("saved search result lost its provenance or position")
	}
}

func TestDecodedPDFSourcePreservesHalfPageInCitationLocation(t *testing.T) {
	var sources []PDFSource
	if err := json.Unmarshal([]byte(`[
		{"page":2,"text":"first source"},
		{"page":3,"coordinateSpace":"percent","rects":[[55,10,85,25]],"part":"right","layout":"left-right","text":"continued source"}
	]`), &sources); err != nil {
		t.Fatal(err)
	}
	locations := newPDFLocations("document")
	_, saved := locations.addSources(sources, 0, len("first source"))
	if len(saved) != 1 || saved[0].After == nil {
		t.Fatalf("missing continuation location: %+v", saved)
	}
	want := locations.remember(PDFLocation{PDFRegion: PDFRegion{
		Page: 3, CoordinateSpace: "percent", Rects: [][4]float64{{55, 10, 85, 25}},
		Part: "right", Layout: "left-right",
	}})
	after := saved[0].After
	if after.Ref != want.Ref || after.Part != want.Part || after.Layout != want.Layout {
		t.Fatalf("continuation lost its half-page and layout: got %+v, want %+v", after, want)
	}
}

func TestProactivePDFReadingOnlyAppendsToCurrentEvidence(t *testing.T) {
	service := &ChatService{}
	for _, tools := range []bool{true, false} {
		request := PDFQuestion{BookPath: "/test/Paper.pdf", DocumentID: "document", PageCount: 9, Tools: tools}
		baseline, proactive := &pdfSystemPromptRecorder{}, &pdfSystemPromptRecorder{}
		if _, err := service.sendPDFQuestion(context.Background(), baseline, defaultSidebarPrompt, request, nil, nil); err != nil {
			t.Fatal(err)
		}
		request.Proactive = true
		if _, err := service.sendPDFQuestion(context.Background(), proactive, defaultSidebarPrompt, request, nil, nil); err != nil {
			t.Fatal(err)
		}
		if baseline.system != proactive.system || !slices.Equal(baseline.options.Allowed, proactive.options.Allowed) {
			t.Fatal("proactive reading changed the system prompt or available tools")
		}
		want := baseline.options.Evidence
		if strings.Contains(want, proactivePDFInstruction) {
			t.Fatal("the default evidence includes the optional instruction")
		}
		if tools {
			want += "\n" + proactivePDFInstruction
		}
		if proactive.options.Evidence != want {
			t.Fatalf("proactive reading changed more than the evidence suffix (tools=%v)", tools)
		}
	}
}

func TestPDFToolLimitsAndOutlinePagination(t *testing.T) {
	for input, want := range map[int]int{0: 50, -1: 50, 12: 50, 20: 20, 50: 50, 100: 100, 200: 200, 201: 50} {
		o := pdfStreamOptions(PDFQuestion{Tools: true, MaxCalls: input}, "")
		if o.MaxCalls != want || !o.GuardRepeats {
			t.Fatalf("unexpected limit %d for %d", o.MaxCalls, input)
		}
	}
	result, err := outlineResult(context.Background(), &PDFOutline{Total: 5, Offset: 2, Entries: []PDFOutlineEntry{{Title: "Chapter", Level: 1}}})
	if err != nil || !strings.Contains(result.Text, `"nextOffset":3`) {
		t.Fatal(result.Text, err)
	}
	result, err = outlineResult(context.Background(), &PDFOutline{})
	if err != nil || !strings.Contains(result.Text, "no embedded outline") {
		t.Fatal(result.Text, err)
	}
	status := pdfToolStatus(llmkit.ToolStreamProgress{ToolName: "read_pdf_pages", Phase: llmkit.ToolStreamReading, Arguments: json.RawMessage(`{"startPage":4,"endPage":8}`), Calls: 2, MaxCalls: 100})
	if status != "正在读取第 4–8 页 · 2 / 100" {
		t.Fatal(status)
	}
}

func TestPDFBatchBudgetKeepsResumableJSON(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req openai.ChatCompletionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		reply := openai.ChatCompletionMessage{Content: "done"}
		if len(req.Messages) < 3 {
			reply = openai.ChatCompletionMessage{ToolCalls: []openai.ToolCall{{ID: "b", Type: "function", Function: openai.FunctionCall{Name: "read_pdf_pages", Arguments: `{"pages":[1,2,3]}`}}}}
		} else {
			var payload struct {
				Sources     []pdfContextExcerpt
				UnreadPages []int
			}
			for _, m := range req.Messages {
				if m.Role == "tool" {
					if err := json.Unmarshal([]byte(m.Content), &payload); err != nil {
						t.Error(err)
					}
				}
			}
			if len(payload.Sources) != 1 || !slices.Equal(payload.UnreadPages, []int{2, 3}) {
				t.Errorf("lost page boundary: %d, %v", len(payload.Sources), payload.UnreadPages)
			} else {
				s := payload.Sources[0]
				if s.ID != "S2" || !s.Truncated || s.NextOffset == nil || *s.NextOffset != len([]rune(s.Text)) {
					t.Error("lost citation or continuation offset")
				}
			}
		}
		delta, _ := json.Marshal(reply)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":%s}]}\n\ndata: [DONE]\n\n", delta)
	}))
	defer server.Close()
	client, err := llmkit.NewClient(llmkit.Config{APIKey: "test", Model: "test", BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	conv := client.NewWindowConversation()
	conv.SetContextBudget(4096)
	conv.SetMaxTokens(256)
	conv.AddText("read")
	registry := newPDFRegistry()
	tool := registry["read_pdf_pages"]
	tool.Run = func(ctx context.Context, _ json.RawMessage) (llmkit.ToolResult, error) {
		output := PDFToolResult{UnreadPages: []int{3}}
		for i := 1; i <= 2; i++ {
			output.Sources = append(output.Sources, PDFSource{PDFRegion: PDFRegion{Page: i, Part: "full"}, Text: strings.Repeat("字", 6000)})
		}
		text, saved := newPDFLocations("doc").toolSources(ctx, tool.Name, output, 1)
		if len(saved) != 1 || saved[0].SourceType != "text" {
			t.Fatal("incorrect citations")
		}
		return llmkit.ToolResult{Text: text}, nil
	}
	registry[tool.Name] = tool
	if err := conv.SendToolStream(context.Background(), llmkit.ToolStreamOptions{Registry: registry, Allowed: []string{tool.Name}, MaxCalls: 1}, func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
}
