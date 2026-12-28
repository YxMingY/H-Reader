package llmkit

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	openai "github.com/sashabaranov/go-openai"
)

func TestObservedStreamReadsUsageAfterFinalText(t *testing.T) {
	cfg := openai.DefaultConfig("test")
	cfg.HTTPClient = &http.Client{Transport: toolTestTransport(func(req *http.Request) (*http.Response, error) {
		var body openai.ChatCompletionRequest
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			return nil, err
		}
		if body.StreamOptions == nil || !body.StreamOptions.IncludeUsage {
			t.Fatal("usage was not requested")
		}
		stream := "data: " + `{"choices":[{"delta":{"content":"reply"}}]}` + "\n\n"
		stream += "data: " + `{"choices":[],"usage":{"prompt_tokens":512,"prompt_tokens_details":{"cached_tokens":128}}}` + "\n\n"
		stream += "data: [DONE]\n\n"
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(stream))}, nil
	})}
	client := &Client{client: openai.NewClientWithConfig(cfg), model: "test"}
	for _, withTools := range []bool{false, true} {
		conv := client.NewConversation()
		conv.AddText("question")
		var input int
		var usage *openai.Usage
		ctx := WithRequestObserver(context.Background(), RequestObserver{
			OnInput: func(tokens int) { input = tokens },
			OnUsage: func(value *openai.Usage) { usage = value },
		})
		var err error
		if withTools {
			err = conv.SendToolStream(ctx, ToolStreamOptions{}, func(string) error { return nil })
		} else {
			err = conv.SendStream(ctx, func(string) error { return nil })
		}
		if err != nil || input <= 0 || usage == nil || usage.PromptTokens != 512 ||
			usage.PromptTokensDetails == nil || usage.PromptTokensDetails.CachedTokens != 128 {
			t.Fatalf("withTools=%t input=%d usage=%+v err=%v", withTools, input, usage, err)
		}
	}
}

func TestFirstContentBeforeStreamEnd(t *testing.T) {
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	cfg := openai.DefaultConfig("test")
	cfg.HTTPClient = cacheUsageHTTPClient{next: &http.Client{Transport: toolTestTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: reader}, nil
	})}}
	client := &Client{client: openai.NewClientWithConfig(cfg), model: "test"}
	conv := client.NewConversation()
	conv.AddText("question")
	ctx, cancel := WithStreamTimeouts(context.Background(), 5*time.Second, 5*time.Second, 10*time.Second)
	defer cancel()
	got := make(chan string, 2)
	done := make(chan error, 1)
	go func() {
		done <- conv.SendToolStream(ctx, ToolStreamOptions{OnProgress: func(ToolStreamProgress) {}}, func(text string) error {
			got <- text
			return nil
		})
	}()
	// No finish frame or EOF until the first callback arrives.
	go func() {
		io.WriteString(writer, "data: "+`{"choices":[{"delta":{"reasoning_content":"test"}}]}`+"\n\n")
		io.WriteString(writer, "data: "+`{"choices":[{"delta":{"content":"首"}}]}`+"\n\n")
	}()
	select {
	case text := <-got:
		start, first, last := StreamTextTimes(ctx)
		if text != "首" || start.IsZero() || first.Before(start) || first != last {
			t.Fatalf("first=%q start=%v first=%v last=%v", text, start, first, last)
		}
	case err := <-done:
		t.Fatalf("early completion: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("first character held until stream end")
	}
	io.WriteString(writer, "data: "+`{"choices":[{"delta":{"content":"字"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	writer.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
