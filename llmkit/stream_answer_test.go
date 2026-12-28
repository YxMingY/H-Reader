package llmkit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

func TestToolAnswerCompletion(t *testing.T) {
	const end = "data: [DONE]\n\n"
	frame := func(content, reason string) string {
		encoded, _ := json.Marshal(content)
		return fmt.Sprintf("data: {\"choices\":[{\"delta\":{\"content\":%s},\"finish_reason\":%q}]}\n\n", encoded, reason)
	}
	for _, tc := range []struct {
		name       string
		final      []string
		answer     string
		status     StreamAnswerStatus
		wantEmpty  bool
		limitError error
		maxCalls   int
	}{
		{name: "reasoning exhausted", final: []string{`data: {"choices":[{"delta":{"reasoning_content":"sample"},"finish_reason":"length"}]}` + "\n\n" + end}, limitError: ErrReasoningLimit},
		{name: "reasoning exhausted by usage", final: []string{frame("", "stop") + `data: {"choices":[],"usage":{"completion_tokens":1024,"completion_tokens_details":{"reasoning_tokens":1024}}}` + "\n\n" + end}, limitError: ErrReasoningLimit},
		{name: "normal", final: []string{frame("Answer", "stop") + end}, answer: "Answer"},
		{name: "length with text", final: []string{frame("Partial", "length") + end}, answer: "Partial", status: StreamAnswerLength},
		{name: "unterminated last line", final: []string{strings.TrimSpace(frame("Partial", ""))}, answer: "Partial", status: StreamAnswerInterrupted},
		{name: "empty length", final: []string{frame("", "length") + end}, limitError: ErrOutputLimit},
		{name: "empty twice", final: []string{frame("", "stop") + end, frame("", "stop") + end}, wantEmpty: true},
		{name: "empty at tool limit", final: []string{frame("", "stop") + end, frame("", "length") + end}, limitError: ErrOutputLimit, maxCalls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests []openai.ChatCompletionRequest
			config := openai.DefaultConfig("test")
			config.HTTPClient = cacheUsageHTTPClient{next: &http.Client{Transport: toolTestTransport(func(r *http.Request) (*http.Response, error) {
				var req openai.ChatCompletionRequest
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					return nil, err
				}
				index := len(requests)
				requests = append(requests, req)
				var body string
				switch {
				case index == 0:
					body = frame("Reading the PDF.", "") +
						`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"read-1","type":"function","function":{"name":"read","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}` + "\n\n" + end
				case index <= len(tc.final):
					body = tc.final[index-1]
				default:
					return nil, errors.New("unexpected request")
				}
				return &http.Response{StatusCode: http.StatusOK,
					Header: http.Header{"Content-Type": {"text/event-stream"}},
					Body:   io.NopCloser(strings.NewReader(body))}, nil
			})}}
			client := &Client{client: openai.NewClientWithConfig(config), model: "test"}
			conv := client.NewConversation().SetMaxTokens(1024)
			conv.AddText("Explain the page")
			registry := ToolRegistry{}
			err := registry.Register(Tool{Name: "read", Parameters: json.RawMessage(`{"type":"object"}`), Run: func(context.Context, json.RawMessage) (ToolResult, error) {
				return ToolResult{Text: "Original PDF evidence"}, nil
			}})
			if err != nil {
				t.Fatal(err)
			}

			var answer strings.Builder
			var narration []string
			var status StreamAnswerStatus
			ctx := WithStreamAnswerStatus(context.Background(), func(value StreamAnswerStatus) { status = value })
			maxCalls := tc.maxCalls
			if maxCalls == 0 {
				maxCalls = 50
			}
			err = conv.SendToolStream(ctx, ToolStreamOptions{
				Registry: registry, Allowed: []string{"read"}, MaxCalls: maxCalls,
				OnProgress: func(event ToolStreamProgress) {
					if event.DiscardText {
						answer.Reset()
					}
					if event.Narration != "" {
						narration = append(narration, event.Narration)
					}
				},
			}, func(chunk string) error { answer.WriteString(chunk); return nil })
			if tc.limitError != nil {
				if !errors.Is(err, tc.limitError) || len(conv.turns) != 0 {
					t.Fatalf("limit: %v", err)
				}
			} else if tc.wantEmpty {
				if !errors.Is(err, ErrEmptyStreamAnswer) || len(conv.turns) != 0 {
					t.Fatalf("empty answer committed or wrong error: %v", err)
				}
			} else if err != nil || len(conv.turns) != 1 || conv.turns[0].Assistant.Content != tc.answer {
				t.Fatalf("unexpected persisted answer: %v", err)
			}
			if answer.String() != tc.answer || status != tc.status || strings.Join(narration, "") != "Reading the PDF." {
				t.Fatalf("answer=%q status=%q narration=%q", answer.String(), status, narration)
			}
			if len(requests) != 1+len(tc.final) {
				t.Fatalf("unexpected request count: %d", len(requests))
			}
			if len(tc.final) == 2 {
				retry := requests[2]
				if len(retry.Tools) != 0 || retry.Messages[len(retry.Messages)-1].Content != finalAnswerInstruction {
					t.Fatal("retry did not ask for an answer without tools")
				}
				found := false
				for _, message := range retry.Messages {
					found = found || message.Role == openai.ChatMessageRoleTool && message.Content == "Original PDF evidence"
				}
				if !found {
					t.Fatal("retry lost the PDF evidence")
				}
			}
		})
	}
}
