package llmkit

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

func summaryTestClient(t *testing.T, handler func(context.Context, openai.ChatCompletionRequest) (string, error)) *Client {
	t.Helper()
	config := openai.DefaultConfig("synthetic-key")
	config.HTTPClient = &http.Client{Transport: toolTestTransport(func(r *http.Request) (*http.Response, error) {
		var request openai.ChatCompletionRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			return nil, err
		}
		reply, err := handler(r.Context(), request)
		if err != nil {
			return nil, err
		}
		data, err := json.Marshal(openai.ChatCompletionResponse{Choices: []openai.ChatCompletionChoice{{Message: openai.ChatCompletionMessage{Content: reply}}}})
		if err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(string(data)))}, nil
	})}
	return &Client{client: openai.NewClientWithConfig(config), model: "test-model"}
}

func summaryTestRequest(request openai.ChatCompletionRequest) bool {
	return request.Messages[0].Content == summaryInstruction
}

func summaryTestTurn(question, answer string) conversationTurn {
	return conversationTurn{
		User:      openai.ChatCompletionMessage{Role: openai.ChatMessageRoleUser, Content: question},
		Assistant: openai.ChatCompletionMessage{Role: openai.ChatMessageRoleAssistant, Content: answer},
	}
}

func TestBudgetThirtyShortTurnsRemainVerbatim(t *testing.T) {
	calls := 0
	client := summaryTestClient(t, func(_ context.Context, request openai.ChatCompletionRequest) (string, error) {
		if summaryTestRequest(request) {
			t.Fatal("short conversation made a summary request")
		}
		calls++
		if len(request.Messages) != calls*2-1 {
			t.Errorf("call %d: incomplete history (%d messages)", calls, len(request.Messages))
		}
		return "answer", nil
	})
	conv := client.NewBudgetConversation()
	conv.SetContextBudget(256*1024, 6)
	conv.SetMaxTokens(4096)
	for i := 0; i < 30; i++ {
		conv.AddText(fmt.Sprintf("question %d", i))
		preview, err := conv.PreviewInput(nil)
		if err != nil || preview.WillCompact || preview.InputTooLarge {
			t.Fatalf("preview %d: %+v %v", i, preview, err)
		}
		if _, err := conv.Send(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 30 || len(conv.turns) != 30 || conv.covered != 0 || len(conv.summaryHistory) != 0 {
		t.Fatal("short conversation changed compaction state")
	}
}

func TestBudgetBatchedSummaryPreservesMultimodalTextAndToolIdentity(t *testing.T) {
	const budget = 3000
	const imageURL = "data:image/png;base64,DO_NOT_SEND_THIS_IMAGE"
	var sources []string
	client := summaryTestClient(t, func(_ context.Context, request openai.ChatCompletionRequest) (string, error) {
		if total := estimateRequestInput(request) + request.MaxTokens; total > budget {
			t.Fatalf("request estimate %d exceeds budget %d", total, budget)
		}
		if summaryTestRequest(request) {
			if request.MaxTokens < 1 || request.MaxTokens > 4096 {
				t.Fatalf("invalid summary output reserve %d", request.MaxTokens)
			}
			source := request.Messages[1].Content
			if strings.Contains(source, imageURL) || strings.Contains(source, "DO_NOT_SEND_THIS_IMAGE") {
				t.Fatal("summary received image bytes")
			}
			sources = append(sources, source)
			if strings.Contains(source, "工具结果") && !strings.Contains(source, "tool result call-qa (read_pages)") {
				t.Fatal("split tool result lost call identity")
			}
			return "saved notes", nil
		}
		if len(request.Messages) != 14 || request.Messages[1].Content != "recent question 0" {
			t.Errorf("final request did not retain the latest six complete turns: %d messages", len(request.Messages))
		}
		return "answer", nil
	})
	conv := client.NewBudgetConversation()
	conv.SetContextBudget(budget, 6)
	conv.SetMaxTokens(400)
	old := summaryTestTurn("", "Old answer with source p. 7")
	old.Evidence = "QA sample.pdf, page 7"
	old.User.MultiContent = []openai.ChatMessagePart{
		{Type: openai.ChatMessagePartTypeText, Text: "请解释图中的公式"},
		{Type: openai.ChatMessagePartTypeImageURL, ImageURL: &openai.ChatMessageImageURL{URL: imageURL}},
	}
	old.ToolMessages = []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleAssistant, ToolCalls: []openai.ToolCall{{ID: "call-qa", Type: openai.ToolTypeFunction, Function: openai.FunctionCall{Name: "read_pages", Arguments: `{"pages":[7]}`}}}},
		{Role: openai.ChatMessageRoleTool, ToolCallID: "call-qa", Content: strings.Repeat("工具结果", 3000)},
		{Role: openai.ChatMessageRoleUser, MultiContent: []openai.ChatMessagePart{{Type: openai.ChatMessagePartTypeText, Text: "截图说明"}, {Type: openai.ChatMessagePartTypeImageURL, ImageURL: &openai.ChatMessageImageURL{URL: imageURL}}}},
	}
	conv.commitTurn(old)
	for i := 0; i < 6; i++ {
		conv.commitTurn(summaryTestTurn(fmt.Sprintf("recent question %d", i), "recent answer"))
	}
	conv.AddText("continue")
	if _, err := conv.Send(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sources) < 3 || conv.covered != 1 || len(conv.turns) != 8 {
		t.Fatalf("batch count=%d, coverage=%d, turns=%d", len(sources), conv.covered, len(conv.turns))
	}
	combined := strings.Join(sources, "\n")
	for _, want := range []string{"请解释图中的公式", "QA sample.pdf, page 7", "tool call call-qa (read_pages)", `{"pages":[7]}`, "截图说明", "Old answer with source p. 7", "[Image retained in the original conversation]"} {
		if !strings.Contains(combined, want) {
			t.Errorf("missing summary input %q", want)
		}
	}
	if conv.turns[0].User.MultiContent[1].ImageURL.URL != imageURL || len(conv.turns[0].ToolMessages) != 3 {
		t.Fatal("original multimodal turn was changed")
	}
}

func TestBudgetCompactionIsTransactionalOnInternalAndFinalFailures(t *testing.T) {
	for _, failure := range []string{"summary", "answer", "cancel", "timeout", "summary growth"} {
		t.Run(failure, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			client := summaryTestClient(t, func(_ context.Context, request openai.ChatCompletionRequest) (string, error) {
				if summaryTestRequest(request) {
					switch failure {
					case "summary":
						return "", fmt.Errorf("summary failed")
					case "timeout":
						return "", context.DeadlineExceeded
					case "summary growth":
						return strings.Repeat("oversized summary ", 1000), nil
					case "cancel":
						cancel()
						return "saved notes", nil
					}
					return "saved notes", nil
				}
				return "", fmt.Errorf("final answer failed")
			})
			conv := client.NewBudgetConversation()
			conv.SetContextBudget(3000, 6)
			conv.SetMaxTokens(400)
			conv.commitTurn(summaryTestTurn(strings.Repeat("a", 10000), "old answer"))
			for i := 0; i < 6; i++ {
				conv.commitTurn(summaryTestTurn("recent question", "recent answer"))
			}
			conv.AddText("continue")
			before, err := conv.ExportJSON()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := conv.Send(ctx); err == nil {
				t.Fatal("failed send was reported as success")
			}
			after, err := conv.ExportJSON()
			if err != nil || after != before {
				t.Fatal("failed request changed persisted state")
			}
		})
	}
}

func TestBudgetSummaryOutputGrowthRequestsShorterNotes(t *testing.T) {
	calls := 0
	client := summaryTestClient(t, func(_ context.Context, request openai.ChatCompletionRequest) (string, error) {
		if summaryTestRequest(request) {
			calls++
			if calls == 1 {
				return strings.Repeat("wide ", 800), nil
			}
			if calls == 2 && request.MaxTokens >= 512 {
				t.Fatal("summary retry did not reduce its output limit")
			}
			return "shortened notes", nil
		}
		return "answer", nil
	})
	conv := client.NewBudgetConversation()
	conv.SetContextBudget(3500, 6)
	conv.SetMaxTokens(400)
	conv.commitTurn(summaryTestTurn(strings.Repeat("a", 12000), "previous"))
	for i := 0; i < 6; i++ {
		conv.commitTurn(summaryTestTurn("recent", "recent answer"))
	}
	conv.AddText("continue")
	if _, err := conv.Send(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls < 2 || conv.summary != "shortened notes" || conv.covered != 1 {
		t.Fatalf("shortened summary did not commit: calls=%d summary=%q coverage=%d", calls, conv.summary, conv.covered)
	}
}

func TestBudgetSummaryOutputSizing(t *testing.T) {
	for _, test := range []struct{ input, want int }{{100, 512}, {20000, 1000}, {100000, 4096}} {
		if got := desiredSummaryTokens(test.input); got != test.want {
			t.Errorf("input %d: reserve=%d want %d", test.input, got, test.want)
		}
	}
}

func TestBudgetManualCompactionRetainsFiftySnapshots(t *testing.T) {
	client := summaryTestClient(t, func(_ context.Context, request openai.ChatCompletionRequest) (string, error) {
		if !summaryTestRequest(request) {
			t.Fatal("manual compaction must only send an internal summary request")
		}
		return "current notes", nil
	})
	conv := client.NewBudgetConversation()
	conv.SetContextBudget(16384, 6)
	conv.SetMaxTokens(4096)
	for i := 0; i < 6; i++ {
		conv.commitTurn(summaryTestTurn("question", "answer"))
	}
	for i := 0; i < 52; i++ {
		conv.commitTurn(summaryTestTurn("another question", "another answer"))
		changed, err := conv.CompactHistory(context.Background())
		if !changed || err != nil {
			t.Fatalf("compaction %d: changed=%t err=%v", i, changed, err)
		}
	}
	if len(conv.turns) != 58 || len(conv.summaryHistory) != 50 || conv.summaryHistory[0].TurnCount != 3 || conv.covered != 52 {
		t.Fatal("summary snapshot count or full history changed")
	}
	if n := conv.RollbackMessages(8); n != 8 || conv.covered != 50 || len(conv.summaryHistory) != 48 {
		t.Fatal("rollback failed to restore an older snapshot")
	}
}
