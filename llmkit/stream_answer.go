package llmkit

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	openai "github.com/sashabaranov/go-openai"
)

var ErrEmptyStreamAnswer = errors.New("模型没有返回正文，请重试")

type visibleReasoningKey struct{}

// WithVisibleReasoning receives only the provider's explicit reasoning_content field.
func WithVisibleReasoning(ctx context.Context, emit func(string)) context.Context {
	return context.WithValue(ctx, visibleReasoningKey{}, emit)
}

var ErrReasoningLimit = errors.New("模型在输出正文前已用完推理和回答额度，请提高输出上限或降低思考强度")
var ErrOutputLimit = errors.New("已达到输出上限，尚未生成正文，请提高输出上限")

type streamBoundaryKey struct{}

type streamBoundary struct {
	observed bool
	done     bool
}

// StreamAnswerStatus describes a reply that can be displayed but did not finish.
type StreamAnswerStatus string

const (
	StreamAnswerLength      StreamAnswerStatus = "length"
	StreamAnswerInterrupted StreamAnswerStatus = "interrupted"
)

type streamAnswerStatusKey struct{}

// WithStreamAnswerStatus reports the completion status of a reply that is committed.
func WithStreamAnswerStatus(ctx context.Context, report func(StreamAnswerStatus)) context.Context {
	return context.WithValue(ctx, streamAnswerStatusKey{}, report)
}

type streamRound struct {
	openai.ChatCompletionMessage
	finish      openai.FinishReason
	interrupted bool
}

func (r streamRound) finishError() error {
	if r.finish == openai.FinishReasonContentFilter {
		return errors.New("模型服务停止了这条回答")
	}
	if len(r.ToolCalls) > 0 && (r.interrupted || r.finish == openai.FinishReasonLength) {
		return errors.New("模型的工具调用不完整，请重试")
	}
	return nil
}

func (r streamRound) reportStatus(ctx context.Context) {
	report, _ := ctx.Value(streamAnswerStatusKey{}).(func(StreamAnswerStatus))
	if report == nil {
		return
	}
	switch {
	case r.finish == openai.FinishReasonLength:
		report(StreamAnswerLength)
	case r.interrupted:
		report(StreamAnswerInterrupted)
	default:
		report("")
	}
}

// SavedToolNarration reads the assistant's visible tool narration in stored turns.
func SavedToolNarration(state string, answers []string) [][]string {
	var snapshot conversationJSONSnapshot
	if json.Unmarshal([]byte(state), &snapshot) != nil || len(snapshot.Turns) != len(answers) {
		return nil
	}
	result := make([][]string, len(answers))
	for i, turn := range snapshot.Turns {
		if turn.Assistant.Content != answers[i] {
			return nil
		}
		for _, message := range turn.ToolMessages {
			text := strings.TrimSpace(message.Content)
			if message.Role == openai.ChatMessageRoleAssistant && len(message.ToolCalls) > 0 && text != "" && !malformedToolOutput(text) {
				result[i] = append(result[i], text)
			}
		}
	}
	return result
}
