package llmkit

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	openai "github.com/sashabaranov/go-openai"
)

// RequestObserver reports each model request's estimated input and returned usage.
type RequestObserver struct {
	OnInput func(estimatedTokens int)
	OnUsage func(*openai.Usage)
}

type requestObserverKey struct{}

func WithRequestObserver(ctx context.Context, observer RequestObserver) context.Context {
	return context.WithValue(ctx, requestObserverKey{}, observer)
}

func requestObserver(ctx context.Context) RequestObserver {
	observer, _ := ctx.Value(requestObserverKey{}).(RequestObserver)
	return observer
}

func estimateRequestInput(req openai.ChatCompletionRequest) int {
	size := 8
	for _, message := range req.Messages {
		size += modelCounter(req.Model).estimateToolMessage(message)
	}
	for _, tool := range req.Tools {
		encoded, _ := json.Marshal(tool)
		size += modelCounter(req.Model)(string(encoded))
	}
	return size
}

func (conv *Conversation) openObservedStream(ctx context.Context, req openai.ChatCompletionRequest) (*openai.ChatCompletionStream, error) {
	req = conv.client.prepareRequest(ctx, req)
	observer := requestObserver(ctx)
	if observer.OnInput != nil {
		observer.OnInput(estimateRequestInput(req))
	}
	if observer.OnUsage != nil {
		req.StreamOptions = &openai.StreamOptions{IncludeUsage: true}
	}
	watch := watchFor(ctx)
	watch.begin()
	stream, err := conv.client.client.CreateChatCompletionStream(ctx, req)
	var apiError *openai.APIError
	if req.StreamOptions != nil && errors.As(err, &apiError) &&
		(apiError.HTTPStatusCode == 400 || apiError.HTTPStatusCode == 422) &&
		(strings.Contains(strings.ToLower(apiError.Message), "stream_options") ||
			strings.Contains(strings.ToLower(apiError.Message), "include_usage")) {
		req.StreamOptions = nil
		watch.begin()
		return conv.client.client.CreateChatCompletionStream(ctx, req)
	}
	return stream, err
}
