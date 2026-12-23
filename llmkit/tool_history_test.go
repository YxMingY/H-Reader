package llmkit

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

type toolHistoryConversation interface {
	AddText(string) *Conversation
	SendToolStream(context.Context, ToolStreamOptions, StreamCallback) error
	ExportJSON() (string, error)
	ImportJSON(string) error
	recallToolHistory(context.Context, json.RawMessage) (ToolResult, error)
	RollbackMessages(int) int
}

func TestToolHistorySharedAcrossConversationPolicies(t *testing.T) {
	for _, windowed := range []bool{false, true} {
		t.Run(fmt.Sprintf("windowed=%t", windowed), func(t *testing.T) {
			var requests []openai.ChatCompletionRequest
			config := openai.DefaultConfig("test-key")
			config.HTTPClient = &http.Client{Transport: toolTestTransport(func(request *http.Request) (*http.Response, error) {
				var body openai.ChatCompletionRequest
				if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
					return nil, err
				}
				requests = append(requests, body)
				delta := `{"content":"Answer."}`
				switch len(requests) {
				case 2:
					delta = `{"tool_calls":[{"index":0,"id":"image_call","type":"function","function":{"name":"sample_image","arguments":"{}"}}]}`
				case 6:
					delta = `{"tool_calls":[{"index":0,"id":"recall_call","type":"function","function":{"name":"recall_tool_history","arguments":"{\"query\":\"screenshot\",\"image\":true}"}}]}`
				}
				stream := fmt.Sprintf("data: {\"choices\":[{\"delta\":%s}]}\n\ndata: [DONE]\n\n", delta)
				return &http.Response{
					StatusCode: 200,
					Header:     http.Header{"Content-Type": {"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader(stream)),
				}, nil
			})}
			client := &Client{client: openai.NewClientWithConfig(config), model: "test-model"}
			newConv := func() toolHistoryConversation {
				if windowed {
					conv := client.NewWindowConversation()
					conv.SetWindowSize(1)
					conv.SetContextBudget(16_384)
					return conv
				}
				conv := client.NewBudgetConversation()
				conv.SetContextBudget(16_384, 4)
				return conv
			}
			registry := make(ToolRegistry)
			if err := registry.Register(Tool{
				Name: "sample_image", Parameters: json.RawMessage(`{"type":"object"}`),
				Run: func(context.Context, json.RawMessage) (ToolResult, error) {
					return ToolResult{Text: "Screenshot [S1]", Image: "data:image/jpeg;base64,YQ=="}, nil
				},
			}); err != nil {
				t.Fatal(err)
			}
			conv := newConv()
			say := func(text string, options ToolStreamOptions) {
				t.Helper()
				conv.AddText(text)
				if err := conv.SendToolStream(context.Background(), options, func(string) error { return nil }); err != nil {
					t.Fatal(err)
				}
			}
			say("Older question", ToolStreamOptions{})
			say("Look at the image", ToolStreamOptions{Registry: registry, Allowed: []string{"sample_image"}, MaxCalls: 2})
			state, err := conv.ExportJSON()
			if err != nil {
				t.Fatal(err)
			}
			conv = newConv()
			if err := conv.ImportJSON(state); err != nil {
				t.Fatal(err)
			}
			say("Continue explaining the image", ToolStreamOptions{})

			last := requests[3].Messages
			var replayed []openai.ChatCompletionMessage
			for _, message := range last {
				if len(message.ToolCalls) > 0 || message.Role == openai.ChatMessageRoleTool || len(message.MultiContent) > 0 {
					replayed = append(replayed, message)
				}
				if windowed && message.Content == "Older question" {
					t.Fatal("older turn escaped the recent-turn window")
				}
			}
			original := requests[2].Messages
			toolMessages := original[len(original)-3:]
			if len(replayed) != 3 || !reflect.DeepEqual(toolMessages, replayed) {
				t.Fatalf("follow-up did not receive the complete image tool exchange: %+v", last)
			}

			say("Ask again", ToolStreamOptions{})

			if windowed {
				for _, message := range requests[4].Messages {
					if message.ToolCallID == "image_call" {
						t.Fatal("tool output remained in context after its entire turn left the window")
					}
				}
			}
			say("Recall the old screenshot", ToolStreamOptions{RecallHistory: true, RecallImages: true, MaxCalls: 2})
			var recalledText, recalledImage bool
			for _, message := range requests[6].Messages {
				if message.ToolCallID == "recall_call" && strings.Contains(message.Content, "Screenshot [S1]") {
					recalledText = true
				}
				for _, part := range message.MultiContent {
					if part.ImageURL != nil && part.ImageURL.URL == "data:image/jpeg;base64,YQ==" {
						recalledImage = true
					}
				}
			}
			if !recalledText || !recalledImage {
				t.Fatal("recall tool did not recover archived text and image")
			}
			if conv.RollbackMessages(4) != 4 {
				t.Fatal("expected four turns to roll back")
			}
			if archived, err := conv.recallToolHistory(context.Background(), json.RawMessage(`{"turn":2}`)); err != nil || strings.Contains(archived.Text, "Screenshot [S1]") {
				t.Fatal("tool history survived rollback of its associated turn")
			}
		})
	}
}
