package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	openai "github.com/sashabaranov/go-openai"
	"hreader/llmkit"
)

func selectionQuestion() PDFQuestion {
	return PDFQuestion{Message: "解释这个词", DocumentID: "document", BookPath: "/test/Paper.pdf",
		PageCount: 8, Tools: true,
		Anchor: &PDFAnchor{DocumentID: "document", Quote: "selected unique words", Regions: []PDFRegion{
			{Page: 5, Rects: [][4]float64{{10, 20, 45, 30}}, CoordinateSpace: "percent", Part: "left", Layout: "left-right"},
		}},
	}
}

func multipleSelectionQuestion() PDFQuestion {
	request := selectionQuestion()
	request.Anchors = []PDFAnchor{*request.Anchor, {
		DocumentID: request.DocumentID, Quote: "second independent quote", Regions: []PDFRegion{
			{Page: 7, CoordinateSpace: "percent", Rects: [][4]float64{{55, 50, 90, 60}}, Part: "right", Layout: "left-right"},
		},
	}}
	request.Anchor = nil
	return request
}

func TestSidebarSelectionIsAppendedOnceWithoutInitialPageText(t *testing.T) {
	request := selectionQuestion()
	request.Initial = []PDFSource{{PDFRegion: PDFRegion{Page: 5}, Text: "unrequested page text"}}
	message := pdfSelectionMessage(request)
	if !strings.HasPrefix(message, request.Message+"\n\n") || strings.Count(message, request.Anchor.Quote) != 1 {
		t.Fatal("question or selected text was lost or duplicated", message)
	}
	for _, want := range []string{`"page":5`, `"part":"left"`, `"layout":"left-right"`, `"rects":[[10,20,45,30]]`, `"coordinateSpace":"percent"`, "page 和 part", "【阅读提示】"} {
		if !strings.Contains(message, want) {
			t.Fatalf("missing %q in %s", want, message)
		}
	}
	evidence, sources, _ := preparePDFQuestion(request)
	if len(sources) != 1 || sources[0].SourceType != "selection" || strings.Contains(evidence, request.Anchor.Quote) || strings.Contains(evidence, "unrequested page text") {
		t.Fatal("selection was duplicated in evidence or page text was preloaded")
	}
	request.Tools = false
	message = pdfSelectionMessage(request)
	if !strings.Contains(message, "未启用 PDF 工具") || strings.Contains(message, "调用 read_pdf_page") {
		t.Fatal("disabled tools were advertised", message)
	}
	options := pdfStreamOptions(request, evidence)
	if len(options.Allowed) != 0 || options.RecallHistory {
		t.Fatal("disabled tools are callable")
	}
	request.Anchor = nil
	if pdfSelectionMessage(request) != request.Message {
		t.Fatal("ordinary message gained selection guidance")
	}
}

func TestSidebarSelectionPositionsSurviveSave(t *testing.T) {
	request := selectionQuestion()
	request.Anchor.Regions = append(request.Anchor.Regions, PDFRegion{Page: 6, CoordinateSpace: "percent", Rects: [][4]float64{{55, 20, 90, 30}}, Part: "right"})
	encoded, err := json.Marshal(ChatMessageRecord{Role: "user", Content: request.Message, PDFAnchor: request.Anchor})
	if err != nil {
		t.Fatal(err)
	}
	var restored ChatMessageRecord
	if err := json.Unmarshal(encoded, &restored); err != nil {
		t.Fatal(err)
	}
	request.Anchor = restored.PDFAnchor
	message := pdfSelectionMessage(request)
	for _, want := range []string{`"page":5`, `"page":6`, `"rects":[[55,20,90,30]]`, `"coordinateSpace":"percent"`, "左上角", "右下角"} {
		if !strings.Contains(message, want) {
			t.Fatalf("missing %q: %s", want, message)
		}
	}
	if strings.Contains(message, `"id"`) || strings.Contains(message, `"pdf_`) || strings.Contains(message, "selection ID") {
		t.Fatal("selection IDs still sent", message)
	}
}

func TestSidebarSelectionToolUsesPageAndPart(t *testing.T) {
	sidebar := pdfStreamOptions(selectionQuestion(), "")
	for _, options := range []llmkit.ToolStreamOptions{sidebar, pdfStreamOptions(PDFQuestion{Tools: true}, "")} {
		schema := string(options.Registry["read_pdf_half"].Parameters)
		if strings.Contains(schema, `"selection"`) || !strings.Contains(schema, `"required":["page","part"]`) {
			t.Fatal("unexpected page tool schema", schema)
		}
	}
	status := pdfToolStatus(llmkit.ToolStreamProgress{Phase: llmkit.ToolStreamReading, ToolName: "read_pdf_half", Arguments: json.RawMessage(`{"page":5,"part":"left"}`)})
	if !strings.Contains(status, "第 5 页") {
		t.Fatal(status)
	}
}

func TestSidebarSelectionModelRequestAndHistory(t *testing.T) {
	request := multipleSelectionQuestion()
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body openai.ChatCompletionRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		last := body.Messages[len(body.Messages)-1]
		var response openai.ChatCompletionMessage
		if calls == 1 {
			if last.Role != "user" || last.Content != pdfSelectionMessage(request) || strings.Contains(last.Content, "HALF PAGE CONTENT") {
				t.Error("first model request did not contain the selection-only user message")
			}
			response.ToolCalls = []openai.ToolCall{{ID: "read", Type: "function", Function: openai.FunctionCall{Name: "read_pdf_half", Arguments: `{"page":5,"part":"left"}`}}}
		} else {
			if last.Role != "tool" || !strings.Contains(last.Content, "HALF PAGE CONTENT") {
				t.Error("on-demand tool result missing")
			}
			response.Content = "Explanation"
		}
		delta, _ := json.Marshal(response)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":%s}]}\n\ndata: [DONE]\n\n", delta)
	}))
	defer server.Close()
	client, err := llmkit.NewClient(llmkit.Config{APIKey: "test", Model: "test", BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	conv := client.NewBudgetConversation()
	conv.SetContextBudget(16000, 4)
	conv.AddText(pdfSelectionMessage(request))
	options := pdfStreamOptions(request, "")
	read := options.Registry["read_pdf_half"]
	read.Run = func(_ context.Context, args json.RawMessage) (llmkit.ToolResult, error) {
		var input struct {
			Page int
			Part string
		}
		if err := json.Unmarshal(args, &input); err != nil || input.Page != 5 || input.Part != "left" {
			t.Fatalf("page/part missing: %s %v", args, err)
		}
		return llmkit.ToolResult{Text: "HALF PAGE CONTENT"}, nil
	}
	options.Registry["read_pdf_half"] = read
	if err := conv.SendToolStream(context.Background(), options, func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("got %d model requests", calls)
	}
	saved, err := conv.ExportJSON()
	if err != nil {
		t.Fatal(err)
	}
	restored := client.NewBudgetConversation()
	if err := restored.ImportJSON(saved); err != nil {
		t.Fatal(err)
	}
	state, err := restored.ExportJSON()
	if err != nil || !strings.Contains(state, "selected unique words") || !strings.Contains(state, "second independent quote") || !strings.Contains(state, "HALF PAGE CONTENT") || !strings.Contains(state, `percent`) {
		t.Fatal("selection or tool history was lost after reload", err)
	}
}

func TestLoadSessionKeepsQuotedTextForMessageCards(t *testing.T) {
	dir, _ := isolatedAPIConfig(t)
	path := dir + "/selection-cards.pdf"
	if err := os.WriteFile(path, []byte("test PDF"), 0600); err != nil {
		t.Fatal(err)
	}
	service := &ChatService{}
	session, err := service.CreateSession("book", path, "Selection cards")
	if err != nil {
		t.Fatal(err)
	}
	scope, err := service.resolveScope("book", path)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := service.loadStoredSession(scope, session.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	anchors := multipleSelectionQuestion().Anchors
	stored.Messages = []ChatMessageRecord{
		{NodeID: "a", Role: "user", Content: "Question from selection menu", PDFAnchors: anchors[:1]},
		{NodeID: "a", Role: "assistant", Content: "Answer"},
		{NodeID: "b", ParentID: "a", Role: "user", Content: "Question after inserting selection", PDFAnchors: anchors},
		{NodeID: "b", ParentID: "a", Role: "assistant", Content: "Answer"},
	}
	if err := service.persistSession(scope, stored); err != nil {
		t.Fatal(err)
	}
	loaded, err := (&ChatService{}).LoadSession("book", path, session.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(loaded)
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Messages []struct {
			PDFAnchors []PDFAnchor `json:"pdfAnchors"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(encoded, &payload); err != nil {
		t.Fatal(err)
	}
	for _, index := range []int{0, 2} {
		got := payload.Messages[index].PDFAnchors
		expected := anchors
		if index == 0 {
			expected = anchors[:1]
		}
		if !reflect.DeepEqual(got, expected) {
			t.Fatalf("message %d lost selections: %+v", index, got)
		}
	}
}

func TestSidebarToolSourcesPreservePercentageGeometry(t *testing.T) {
	request := selectionQuestion()
	source := PDFSource{PDFRegion: request.Anchor.Regions[0], Text: "context"}
	result, saved := newPDFLocations(request.DocumentID).addSources([]PDFSource{source}, 0, pdfSourceCharacterLimit)
	var payload struct {
		Sources []struct {
			ID              string       `json:"id"`
			CoordinateSpace string       `json:"coordinateSpace"`
			Rects           [][4]float64 `json:"rects"`
		} `json:"sources"`
	}
	if err := json.Unmarshal([]byte(result), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Sources) != 1 || payload.Sources[0].ID != "S1" || payload.Sources[0].CoordinateSpace != "percent" || payload.Sources[0].Rects[0] != source.Rects[0] {
		t.Fatal("tool result lost percentage position or citation", result)
	}
	encoded, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	var restored []PDFSource
	if err := json.Unmarshal(encoded, &restored); err != nil {
		t.Fatal(err)
	}
	if restored[0].CoordinateSpace != "percent" || restored[0].Rects[0] != source.Rects[0] {
		t.Fatal("saved source position changed")
	}
}

func TestMultipleSelectionsKeepTheirOwnQuotesAndPositions(t *testing.T) {
	request := multipleSelectionQuestion()
	text := pdfSelectionMessage(request)
	first := strings.Index(text, "{\"documentId\"")
	last := strings.Index(text[first:], "\n")
	var data struct {
		Selections []struct {
			Quote   string
			Regions []PDFRegion
		}
	}
	if err := json.Unmarshal([]byte(text[first:first+last]), &data); err != nil {
		t.Fatal(err)
	}
	if len(data.Selections) != 2 {
		t.Fatal("selection count changed", text)
	}
	for i, anchor := range request.Anchors {
		if data.Selections[i].Quote != anchor.Quote || !reflect.DeepEqual(data.Selections[i].Regions, anchor.Regions) {
			t.Fatal("quote associated with incorrect position", text)
		}
		if strings.Count(text, anchor.Quote) != 1 {
			t.Fatal("duplicate quote", text)
		}
	}
	request.Initial = []PDFSource{{PDFRegion: PDFRegion{Page: 5}, Text: "UNREQUESTED"}}
	evidence, sources, _ := preparePDFQuestion(request)
	if len(sources) != 2 || sources[1].Page != 7 || strings.Contains(evidence, "UNREQUESTED") {
		t.Fatal("page text was preloaded")
	}
	request.Anchors[1].DocumentID = "other-document"
	if request.validateSelections() == nil {
		t.Fatal("accepted a selection from another PDF")
	}
	request.RequestID = "invalid-document-request"
	if err := (&ChatService{}).StreamPdfSessionQuestion(request); err == nil {
		t.Fatal("stream accepted mismatched PDF")
	}
}

func TestPointReadingGuidance(t *testing.T) {
	q := selectionQuestion()
	q.Anchor.Quote = ""
	q.Anchor.Regions[0].Rects = [][4]float64{{30, 40, 30, 40}}
	check := func(read, screenshot bool) {
		t.Helper()
		message := pdfSelectionMessage(q)
		if strings.Contains(message, "主动调用 read_pdf_pages") != read || strings.Contains(message, "render_pdf_region") != screenshot {
			t.Fatal(message)
		}
	}
	check(true, false)
	q.Vision = true
	check(true, true)
	q.Tools = false
	check(false, false)
	q.Tools = true
	q.Images = []string{"image"}
	check(false, false)
	q.Images = nil
	q.Anchor.Quote = "selected"
	check(false, false)
}
