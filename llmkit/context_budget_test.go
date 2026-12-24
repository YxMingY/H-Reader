package llmkit

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

func TestBudgetCompactionAndRollback(t *testing.T) {
	var summaries int
	var summarySource string
	var fail bool
	var last []openai.ChatCompletionMessage
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req openai.ChatCompletionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		reply := "answer " + strings.Repeat("a", 760)
		if strings.HasPrefix(req.Messages[0].Content, "Summarize") {
			summaries++
			summarySource = req.Messages[1].Content
			reply = "summary of old turns"
		} else {
			last = req.Messages
			if fail {
				http.Error(w, "test failure", 500)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(openai.ChatCompletionResponse{
			Choices: []openai.ChatCompletionChoice{{Message: openai.ChatCompletionMessage{
				Role: openai.ChatMessageRoleAssistant, Content: reply,
			}}},
		})
	}))
	defer server.Close()
	client, err := NewClient(Config{APIKey: "test", Model: "test", BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	conv := client.NewBudgetConversation()
	conv.SetSystemPrompt("Current PDF is available through tools.")
	conv.SetMaxTokens(400)
	conv.SetContextBudget(3600, 4)
	for i := 0; i < 5; i++ {
		conv.AddText(fmt.Sprintf("question %d %s", i, strings.Repeat("q", 760)))
		if _, err := conv.Send(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if summaries != 0 {
		t.Fatalf("short conversation made %d summary requests", summaries)
	}
	conv.turns[0].ToolMessages = []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleAssistant, ToolCalls: []openai.ToolCall{{
			ID: "call_earliest", Type: openai.ToolTypeFunction,
			Function: openai.FunctionCall{Name: "read_pdf_pages", Arguments: "{}"},
		}}},
		{Role: openai.ChatMessageRoleTool, ToolCallID: "call_earliest", Content: "tool evidence on page 6"},
	}
	conv.AddText(strings.Repeat("n", 4600))
	fail = true
	if _, err := conv.Send(context.Background()); err == nil || conv.covered != 0 || len(conv.turns) != 5 {
		t.Fatalf("failed send changed state: covered=%d history=%d err=%v", conv.covered, len(conv.turns), err)
	}
	fail = false
	if _, err := conv.Send(context.Background()); err != nil {
		t.Fatal(err)
	}
	if summaries != 2 || conv.covered != 1 || len(last) != 10 {
		t.Fatalf("unexpected compaction: calls=%d covered=%d request=%d", summaries, conv.covered, len(last))
	}
	if !strings.Contains(last[0].Content, "Current PDF is available through tools.") || !strings.Contains(last[0].Content, "summary of old turns") {
		t.Fatal("compaction lost fixed instructions or summary")
	}
	if !strings.Contains(summarySource, "tool evidence on page 6") {
		t.Fatal("summary did not receive the old turn's tool result")
	}
	for i := 1; i < 5; i++ {
		if last[2*i-1].Content != conv.turns[i].User.Content ||
			last[2*i].Content != conv.turns[i].Assistant.Content {
			t.Fatalf("turn %d was not retained verbatim", i)
		}
	}
	saved, err := conv.ExportJSON()
	if err != nil {
		t.Fatal(err)
	}
	restored := client.NewBudgetConversation()
	if err := restored.ImportJSON(saved); err != nil {
		t.Fatal(err)
	}
	restored.SetContextBudget(3600, 4)
	if !strings.Contains(restored.historyWithSystem()[0].Content, "Current PDF is available through tools.") {
		t.Fatal("reload lost fixed instructions")
	}
	if restored.covered != 1 || restored.summary != conv.summary {
		t.Fatal("restored summary did not match")
	}
	if len(restored.turns[0].ToolMessages) != 2 {
		t.Fatal("tool exchange did not survive snapshot restore")
	}
	if restored.RollbackMessages(6) != 6 || restored.covered != 0 || restored.summary != "" {
		t.Fatal("rollback did not invalidate the summary")
	}
	if !strings.Contains(restored.historyWithSystem()[0].Content, "Current PDF is available through tools.") {
		t.Fatal("rollback lost fixed instructions")
	}
	changed, err := conv.CompactHistory(context.Background())
	if err != nil || !changed || conv.covered != 2 || len(conv.turns) != 6 {
		t.Fatalf("manual compaction: changed=%v covered=%d history=%d err=%v", changed, conv.covered, len(conv.turns), err)
	}
	if changed, err := conv.CompactHistory(context.Background()); changed || err != nil {
		t.Fatalf("compaction with only four eligible recent turns: %v %v", changed, err)
	}
	summaryCalls := summaries
	window := client.NewWindowConversation()
	window.SetSystemPrompt("Window instructions")
	window.AddText("first window turn")
	if _, err := window.Chat(context.Background()); err != nil {
		t.Fatal(err)
	}
	window.SetWindowSize(0)
	window.AddText("question with no history")
	if _, err := window.Chat(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(last) != 2 || strings.Contains(last[0].Content, "TRACE_STATE") || summaries != summaryCalls {
		t.Fatalf("zero window sent unexpected context: %d messages, %d summaries", len(last), summaries)
	}
	saved, err = window.ExportJSON()
	if err != nil {
		t.Fatal(err)
	}
	restoredWindow := client.NewWindowConversation()
	if err := restoredWindow.ImportJSON(saved); err != nil {
		t.Fatal(err)
	}
	if restoredWindow.windowSize != 0 {
		t.Fatal("zero window did not survive reload")
	}
	restoredWindow.SetWindowSize(2)
	restoredWindow.AddText("question with two rounds")
	if _, err := restoredWindow.Chat(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(last) != 6 || last[3].Content != "question with no history" || summaries != summaryCalls {
		t.Fatalf("resized window did not recover recent history: %d messages, %d summaries", len(last), summaries)
	}
}

func TestBudgetCompactionPreservesProtectedTurnsThatFit(t *testing.T) {
	conv := (&Client{}).NewBudgetConversation()
	const outputReserve = 400
	conv.SetMaxTokens(outputReserve)
	for i := 0; i < 6; i++ {
		conv.commitTurn(conversationTurn{
			User:      openai.ChatCompletionMessage{Role: "user", Content: strings.Repeat("q", 1200)},
			Assistant: openai.ChatCompletionMessage{Role: "assistant", Content: strings.Repeat("a", 1200)},
		})
	}
	conv.AddText("continue")
	fixed := conv.counter().estimateMessage(conv.CurrentMsg.Build()) + 8 + conv.systemPromptSize(conv.summary)
	for _, keep := range []int{3, 2} {
		t.Run(fmt.Sprintf("keep %d turns", keep), func(t *testing.T) {
			wantEnd := len(conv.turns) - keep
			inputLimit := fixed + conv.estimateHistory(wantEnd, len(conv.turns)) + conv.summaryOverhead() + 128
			conv.SetContextBudget(inputLimit+inputLimit/19+outputReserve, 4)

			plan, err := conv.planContext(0)
			if err != nil {
				t.Fatal(err)
			}
			if !plan.WillCompact || plan.end != wantEnd || plan.size != inputLimit || plan.summaryTokens != 128 {
				t.Fatalf("expected to compact %d turns and use %d tokens, got %+v", wantEnd, inputLimit, plan)
			}
		})
	}
}

func TestContextPreviewMatchesCompactionPlanWithoutChangingHistory(t *testing.T) {
	conv := (&Client{}).NewBudgetConversation()
	conv.SetContextBudget(4000, 4)
	conv.SetMaxTokens(400)
	for i := 0; i < 6; i++ {
		conv.commitTurn(conversationTurn{
			User:      openai.ChatCompletionMessage{Role: "user", Content: strings.Repeat("q", 1200)},
			Assistant: openai.ChatCompletionMessage{Role: "assistant", Content: strings.Repeat("a", 1200)},
		})
	}
	conv.AddText("continue")
	preview, err := conv.PreviewInput(nil)
	if err != nil || !preview.WillCompact || preview.InputTooLarge {
		t.Fatalf("expected compaction: %+v %v", preview, err)
	}
	if len(conv.turns) != 6 || conv.covered != 0 || conv.summary != "" {
		t.Fatal("preview modified the conversation")
	}
	conv.SetContextBudget(16000, 4)
	preview, err = conv.PreviewInput(nil)
	if err != nil || preview.WillCompact || preview.InputTooLarge {
		t.Fatalf("larger budget: %+v %v", preview, err)
	}
	conv.ClearCurrentInput()
	conv.AddText(strings.Repeat("x", 100000))
	preview, err = conv.PreviewInput(nil)
	if err != nil || preview.WillCompact || !preview.InputTooLarge {
		t.Fatalf("oversized input: %+v %v", preview, err)
	}
}

func TestContextPreviewExcludesToolReservationButUsesItForCompaction(t *testing.T) {
	conv := (&Client{}).NewBudgetConversation()
	conv.SetMaxTokens(400)
	conv.SetContextBudget(16000, 1)
	conv.SetSystemPrompt("The current PDF is open and available to tools.")
	for i := 0; i < 3; i++ {
		conv.commitTurn(conversationTurn{
			User:      openai.ChatCompletionMessage{Role: "user", Content: strings.Repeat("q", 800)},
			Assistant: openai.ChatCompletionMessage{Role: "assistant", Content: strings.Repeat("a", 800)},
		})
	}
	conv.AddText("continue")
	conv.turns[0].Evidence = "saved result"
	options := ToolStreamOptions{RecallHistory: true, MaxCalls: 12, Evidence: "Cite PDF sources."}
	actual, err := conv.EstimatedToolInputTokens(options)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := conv.PreviewInput(nil)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := conv.PreviewInput(&options)
	if err != nil || preview.InputTokens != plain.InputTokens+actual {
		t.Fatalf("preview must include definitions and evidence only: %+v, plain %+v, tools %d, error %v", preview, plain, actual, err)
	}
	// Actual input fits, but reserving the first result requires compaction.
	conv.SetContextBudget(preview.InputTokens+512+400, 1)
	preview, err = conv.PreviewInput(&options)
	if err != nil || !preview.WillCompact || preview.InputTooLarge {
		t.Fatalf("reservation must still trigger compaction: %+v %v", preview, err)
	}
	if len(conv.turns) != 3 || conv.covered != 0 {
		t.Fatal("preview changed saved history")
	}
	options.MaxCalls = 0
	withoutResults, err := conv.PreviewInput(&options)
	if err != nil || withoutResults.WillCompact || withoutResults.InputTokens != preview.InputTokens {
		t.Fatalf("disabled calls must not reserve results or change displayed input: %+v %v", withoutResults, err)
	}
	conv.SetContextBudget(preview.InputTokens+400+conv.counter().toolClosingCost()-1, 1)
	closing, err := conv.PreviewInput(&options)
	if err != nil || !closing.WillCompact || closing.InputTooLarge {
		t.Fatalf("closing instructions must fit even when calls are disabled: %+v %v", closing, err)
	}
}

func TestOfflinePreviewAccounting(t *testing.T) {
	for _, model := range []string{"gpt-4o", "gpt-4", "custom"} {
		conv := (&Client{model: model}).NewBudgetConversation()
		conv.SetContextBudget(32000, 3)
		conv.SetMaxTokens(4000)
		conv.SetSystemPrompt("阅读助手")
		conv.AddText("hello world")
		conv.AddImageBase64("")
		opts := ToolStreamOptions{RecallHistory: true, Evidence: "PDF"}
		preview, err := conv.PreviewInput(&opts)
		b := preview.Breakdown
		if err != nil || b.Tools != 0 || b.Images != 1536 || preview.SafetyTokens != 1400 || preview.InputTokens != b.System+b.Images+b.Evidence+b.Framing+b.Draft || model != "custom" && b.Draft != 2 {
			t.Fatalf("%s: %+v %v", model, preview, err)
		}
		conv.turns = append(conv.turns, conversationTurn{Evidence: "saved page"})
		next, err := conv.PreviewInput(&opts)
		if err != nil || next.Breakdown.Tools == 0 {
			t.Fatalf("missing recall: %+v %v", next, err)
		}
	}
}
