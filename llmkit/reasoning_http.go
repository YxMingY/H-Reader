package llmkit

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"

	openai "github.com/sashabaranov/go-openai"
)

type summaryRequestKey struct{}

// reasoningHTTPClient adds provider fields absent from the SDK request.
type reasoningHTTPClient struct {
	next     openai.HTTPDoer
	provider ProviderType
	mode     reasoningMode
	value    string
}

func (client reasoningHTTPClient) Do(request *http.Request) (*http.Response, error) {
	if request.Method != http.MethodPost {
		return client.next.Do(request)
	}
	var fields map[string]json.RawMessage
	switch {
	case client.provider == ProviderDeepSeek && isSummaryRequest(request.Context()):
		fields = map[string]json.RawMessage{"thinking": json.RawMessage(`{"type":"disabled"}`)}
	case client.value == "" || usesDefaultReasoning(request.Context()):
		return client.next.Do(request)
	case client.value == "off":
		switch client.mode {
		case reasoningDeepSeek, reasoningGLM, reasoningGLMMaxOnly:
			fields = map[string]json.RawMessage{"thinking": json.RawMessage(`{"type":"disabled"}`)}
		case reasoningDashScopeDeepSeek, reasoningDashScopeKimi, reasoningDashScopeXHigh, reasoningDashScopeQwen4, reasoningQwenBudget:
			fields = map[string]json.RawMessage{"enable_thinking": json.RawMessage("false")}
		default:
			return client.next.Do(request)
		}
	case client.mode == reasoningDeepSeek || client.mode == reasoningGLM || client.mode == reasoningGLMMaxOnly:
		fields = map[string]json.RawMessage{"thinking": json.RawMessage(`{"type":"enabled"}`)}
	case client.mode == reasoningDashScopeDeepSeek || client.mode == reasoningDashScopeKimi ||
		client.mode == reasoningDashScopeXHigh || client.mode == reasoningDashScopeQwen4:
		fields = map[string]json.RawMessage{"enable_thinking": json.RawMessage(`true`)}
	case client.mode == reasoningQwenBudget:
		fields = map[string]json.RawMessage{
			"enable_thinking": json.RawMessage(`true`),
			"thinking_budget": json.RawMessage(client.value),
		}
	default:
		return client.next.Do(request)
	}

	defer request.Body.Close()
	var payload map[string]json.RawMessage
	if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
		return nil, err
	}
	for key, value := range fields {
		payload[key] = value
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	updated := request.Clone(request.Context())
	updated.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(body)), nil
	}
	updated.Body, _ = updated.GetBody()
	updated.ContentLength = int64(len(body))
	return client.next.Do(updated)
}
