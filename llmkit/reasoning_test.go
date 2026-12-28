package llmkit

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

func reasoningTestClient(t *testing.T, cfg Config, transport toolTestTransport) *Client {
	t.Helper()
	cfg.APIKey = "synthetic-key"
	sdk := openai.DefaultConfig(cfg.APIKey)
	sdk.HTTPClient = &http.Client{Transport: transport}
	client, err := newClient(cfg, sdk)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestReasoningRequestFields(t *testing.T) {
	for _, test := range []struct {
		name     string
		cfg      Config
		want     map[string]string
		streamed bool
	}{
		{"DeepSeek off", Config{Provider: ProviderDeepSeek, Model: "deepseek-flash", ReasoningLevel: "off"}, map[string]string{"thinking": `{"type":"disabled"}`}, false},
		{"GLM off", Config{Provider: "glm", Model: "glm-5.3", ReasoningLevel: "off"}, map[string]string{"thinking": `{"type":"disabled"}`}, false},
		{"DashScope off", Config{Provider: ProviderAliyun, Model: "qwen3.7-plus", ReasoningLevel: "off"}, map[string]string{"enable_thinking": "false"}, false},
		{"gateway off", Config{Provider: ProviderOpenAI, Model: "test", BaseURL: "https://custom.example/v1", ReasoningLevel: "off"}, map[string]string{"reasoning_effort": `"none"`}, false},
		{"OpenAI", Config{Provider: ProviderOpenAI, Model: "gpt-5.2", ReasoningLevel: "medium"},
			map[string]string{"reasoning_effort": `"medium"`, "max_completion_tokens": "1024", "temperature": ""}, false},
		{"OpenAI default", Config{Provider: ProviderOpenAI, Model: "gpt-5.2"},
			map[string]string{"max_completion_tokens": "1024"}, false},
		{"OpenAI without a mapping", Config{Provider: ProviderOpenAI, Model: "gpt-4o-mini", ReasoningLevel: "high"},
			map[string]string{"reasoning_effort": `"high"`}, false},
		{"OpenAI incompatible tools", Config{Provider: ProviderOpenAI, Model: "gpt-5.4", ReasoningLevel: "high"},
			map[string]string{"reasoning_effort": `"high"`, "max_completion_tokens": "1024"}, false},
		{"DeepSeek", Config{Provider: ProviderDeepSeek, Model: "deepseek-flash", ReasoningLevel: "medium"},
			map[string]string{"reasoning_effort": `"high"`, "thinking": `{"type":"enabled"}`}, false},
		{"DeepSeek default", Config{Provider: ProviderDeepSeek, Model: "deepseek-flash"}, nil, false},
		{"Moonshot", Config{Provider: ProviderMoonshot, Model: "kimi-k3.1-pro", ReasoningLevel: "high"},
			map[string]string{"reasoning_effort": `"max"`, "temperature": ""}, false},
		{"DashScope effort", Config{Provider: ProviderAliyun, Model: "qwen3.8-flash", ReasoningLevel: "high"},
			map[string]string{"reasoning_effort": `"xhigh"`, "enable_thinking": "true"}, true},
		{"DashScope DeepSeek", Config{Provider: ProviderAliyun, Model: "deepseek-v4.1-flash", ReasoningLevel: "high"},
			map[string]string{"reasoning_effort": `"max"`, "enable_thinking": "true"}, true},
		{"DashScope budget", Config{Provider: ProviderAliyun, Model: "qwen3.7-plus", ReasoningLevel: "medium"},
			map[string]string{"thinking_budget": "1024", "enable_thinking": "true"}, true},
		{"GLM documented high", Config{Provider: "glm", Model: "glm-5.3-flash", ReasoningLevel: "high"},
			map[string]string{"reasoning_effort": `"max"`, "thinking": `{"type":"enabled"}`}, false},
		{"GLM generic low", Config{Provider: "glm", Model: "glm-5.3-flash", ReasoningLevel: "low"},
			map[string]string{"reasoning_effort": `"low"`, "thinking": `{"type":"enabled"}`}, false},
		{"gateway uses generic effort", Config{Provider: ProviderDeepSeek, Model: "deepseek-flash", ReasoningLevel: "high", BaseURL: "https://custom.example/v1"},
			map[string]string{"reasoning_effort": `"high"`}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			requests := 0
			client := reasoningTestClient(t, test.cfg, func(req *http.Request) (*http.Response, error) {
				requests++
				var fields map[string]json.RawMessage
				if err := json.NewDecoder(req.Body).Decode(&fields); err != nil {
					return nil, err
				}
				for _, field := range []string{"reasoning_effort", "thinking", "enable_thinking", "thinking_budget", "max_completion_tokens"} {
					if got, want := string(fields[field]), test.want[field]; got != want {
						t.Errorf("%s = %q, want %q", field, got, want)
					}
				}
				if _, check := test.want["temperature"]; check && fields["temperature"] != nil {
					t.Error("sent unsupported temperature")
				}
				if fields["max_completion_tokens"] != nil && fields["max_tokens"] != nil {
					t.Error("sent both token limit parameters")
				}
				if (string(fields["stream"]) == "true") != test.streamed {
					t.Error("unexpected streaming mode")
				}
				if test.streamed {
					return reasoningStream(`{"content":"answer"}`), nil
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(
					`{"choices":[{"message":{"role":"assistant","content":"answer"}}]}`))}, nil
			})
			conv := client.NewConversation()
			conv.AddText("question")
			if answer, err := conv.Send(context.Background()); answer != "answer" || err != nil || requests != 1 {
				t.Fatalf("answer = %q, err = %v, requests = %d", answer, err, requests)
			}
		})
	}
}

func TestDeepSeekReasoningSurvivesToolRoundsAndSkipsSummary(t *testing.T) {
	round := 0
	client := reasoningTestClient(t, Config{Provider: ProviderDeepSeek, Model: "deepseek-flash", ReasoningLevel: "high"},
		func(req *http.Request) (*http.Response, error) {
			var payload struct {
				openai.ChatCompletionRequest
				Thinking struct{ Type string }
			}
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				return nil, err
			}
			if isSummaryRequest(req.Context()) {
				if payload.Thinking.Type != "disabled" || payload.ReasoningEffort != "" {
					t.Errorf("incorrect summary settings: %+v", payload)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(
					`{"choices":[{"message":{"role":"assistant","content":"summary"}}]}`))}, nil
			}
			round++
			if payload.ReasoningEffort != "max" || payload.Thinking.Type != "enabled" {
				t.Errorf("incorrect answer settings in round %d", round)
			}
			if round == 1 {
				return reasoningStream(`{"reasoning_content":"mock tool context"}`,
					`{"tool_calls":[{"index":0,"id":"call","type":"function","function":{"name":"read_pdf","arguments":"{}"}}]}`), nil
			}
			if len(payload.Messages) != 3 || payload.Messages[1].ReasoningContent != "mock tool context" {
				t.Errorf("tool request is missing provider context: %+v", payload.Messages)
			}
			return reasoningStream(`{"content":"answer"}`), nil
		})
	conv := client.NewBudgetConversation()
	conv.AddText("question")
	registry := make(ToolRegistry)
	if err := registry.Register(Tool{
		Name: "read_pdf", Parameters: json.RawMessage(`{"type":"object"}`),
		Run: func(context.Context, json.RawMessage) (ToolResult, error) { return ToolResult{Text: "page"}, nil },
	}); err != nil {
		t.Fatal(err)
	}
	var visible strings.Builder
	if err := conv.SendToolStream(context.Background(), ToolStreamOptions{Registry: registry, Allowed: []string{"read_pdf"}, MaxCalls: 2},
		func(chunk string) error { visible.WriteString(chunk); return nil }); err != nil {
		t.Fatal(err)
	}
	if round != 2 || visible.String() != "answer" {
		t.Fatalf("rounds = %d, visible answer = %q", round, visible.String())
	}
	if summary, err := conv.requestSummary(context.Background(), "", "history", 512); err != nil || summary != "summary" {
		t.Fatalf("summary = %q, err = %v", summary, err)
	}
}

func reasoningStream(deltas ...string) *http.Response {
	var stream strings.Builder
	for _, delta := range deltas {
		stream.WriteString(`data: {"choices":[{"delta":` + delta + "}]}\n\n")
	}
	stream.WriteString("data: [DONE]\n\n")
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}},
		Body: io.NopCloser(strings.NewReader(stream.String()))}
}
