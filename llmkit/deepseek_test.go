package llmkit

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

func TestOnlyDeepSeekSummaryDisablesThinking(t *testing.T) {
	for _, provider := range []ProviderType{ProviderDeepSeek, ProviderOpenAI} {
		t.Run(string(provider), func(t *testing.T) {
			type request struct {
				MaxTokens int             `json:"max_tokens"`
				Thinking  json.RawMessage `json:"thinking"`
				Stream    bool            `json:"stream"`
			}
			requests := make(chan request, 2)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var received request
				if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
					http.Error(w, "bad request", http.StatusBadRequest)
					return
				}
				requests <- received
				if received.Stream {
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"answer\"}}]}\n\ndata: [DONE]\n\n"))
					return
				}
				_ = json.NewEncoder(w).Encode(openai.ChatCompletionResponse{
					Choices: []openai.ChatCompletionChoice{{Message: openai.ChatCompletionMessage{Content: "saved summary"}}},
				})
			}))
			defer server.Close()
			client, err := NewClient(Config{Provider: provider, APIKey: "synthetic-key", Model: "test", BaseURL: server.URL})
			if err != nil {
				t.Fatal(err)
			}
			conv := client.NewBudgetConversation()
			conv.SetContextBudget(4096, 6)
			summary, err := conv.summarizeHistory(context.Background(), "", 0, 0, 512)
			if err != nil || summary != "saved summary" {
				t.Fatalf("unexpected summary: %q, %v", summary, err)
			}
			conv.AddText("question")
			if err := conv.SendStream(context.Background(), func(string) error { return nil }); err != nil {
				t.Fatal(err)
			}
			first, second := <-requests, <-requests
			if first.MaxTokens != 512 || first.Stream || second.Stream != true || second.Thinking != nil {
				t.Fatalf("unexpected summary/chat requests: %+v, %+v", first, second)
			}
			if provider == ProviderDeepSeek && string(first.Thinking) != `{"type":"disabled"}` {
				t.Fatalf("DeepSeek summary thinking: %s", first.Thinking)
			}
			if provider != ProviderDeepSeek && first.Thinking != nil {
				t.Fatalf("unexpected thinking field for %s: %s", provider, first.Thinking)
			}
		})
	}
}
