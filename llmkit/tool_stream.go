package llmkit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	openai "github.com/sashabaranov/go-openai"
)

const finalAnswerInstruction = "Answer the original question using the information already available. Do not request more tools or output tool markup."
const toolLimitInstruction = "The tool-reading phase has ended because its call or context budget is exhausted. Answer the original question using the evidence and images already available. State any gaps in the evidence explicitly. Do not request more tools or output tool markup."
const toolLimitResult = "Tool not executed: this turn's tool call allowance is exhausted. Use the evidence already available to answer the user."
const toolLimitFallback = "本轮资料读取已结束，但模型未能完成回答整理。已读取的资料已保存在本轮会话中，你可以继续追问。"

type toolRepeatGuard struct {
	previous string
	count    int
}

// Treat reordered object keys and insignificant whitespace as the same request.
func (g *toolRepeatGuard) repeated(name string, args json.RawMessage) bool {
	var params any
	if err := json.Unmarshal(args, &params); err != nil {
		return false
	}
	normalized, _ := json.Marshal(params)
	key := name + ":" + string(normalized)
	if key == g.previous {
		g.count++
	} else {
		g.previous, g.count = key, 1
	}
	return g.count >= 3
}

type toolBudgetKey struct{}
type toolCounterKey struct{}

func toolCounter(ctx context.Context) tokenCounter {
	if count, ok := ctx.Value(toolCounterKey{}).(tokenCounter); ok {
		return count
	}
	return estimateText
}

// ToolTextFits lets structured tools shorten their output before assigning citations.
func ToolTextFits(ctx context.Context, text string, image bool) bool {
	limit, ok := ctx.Value(toolBudgetKey{}).(int)
	if image {
		limit -= 1600
	}
	return !ok || toolCounter(ctx)(text) <= limit
}

type ToolStreamPhase string

const (
	ToolStreamThinking   ToolStreamPhase = "thinking"
	ToolStreamWaiting    ToolStreamPhase = "waiting"
	ToolStreamCalling    ToolStreamPhase = "calling"
	ToolStreamReading    ToolStreamPhase = "reading"
	ToolStreamRetrying   ToolStreamPhase = "retrying"
	ToolStreamFinalizing ToolStreamPhase = "finalizing"
)

// ToolStreamProgress lets streaming callers discard provisional text when the
// model changes from answering to calling a tool, or needs to retry.
type ToolStreamProgress struct {
	Calls, MaxCalls int
	Phase           ToolStreamPhase
	DiscardText     bool
	Narration       string
	ToolName        string
	Arguments       json.RawMessage
}

type ToolStreamOptions struct {
	Registry      ToolRegistry
	Allowed       []string
	Evidence      string
	MaxCalls      int
	GuardRepeats  bool
	RecallHistory bool
	RecallImages  bool
	OnProgress    func(ToolStreamProgress)
}

// SendToolStream executes tools and commits the complete turn on success.
func (conv *Conversation) SendToolStream(ctx context.Context, options ToolStreamOptions, callback StreamCallback) error {
	options = conv.withHistoryTool(options)
	return conv.sendToolStream(ctx, options, 0, callback)
}

func (conv *Conversation) sendToolStream(ctx context.Context, options ToolStreamOptions, limit int, callback StreamCallback) error {
	definitions, selected, err := options.Registry.selectTools(options.Allowed)
	if err != nil {
		return err
	}
	original := conv.CurrentMsg.Build()
	request := conv.currentRequestOptions()
	history := conv.historyWithSystem()
	evidence := openai.ChatCompletionMessage{Role: openai.ChatMessageRoleUser, Content: options.Evidence}
	ctx = context.WithValue(ctx, toolCounterKey{}, conv.counter())
	reserve := request.MaxTokens
	if limit <= 0 {
		limit = 262_144 + reserve
	}
	limit -= safetyMargin(limit - reserve)
	used := reserve + 8 + conv.counter().estimateMessage(original) + conv.counter().estimateMessage(evidence)
	for _, definition := range definitions {
		encoded, _ := json.Marshal(definition)
		used += conv.counter()(string(encoded))
	}
	for _, message := range history {
		used += conv.counter().estimateToolMessage(message)
	}
	// Reserve both closing instructions before reading, so a full context can
	// still ask the model to finish and correct one invalid closing response.
	if len(definitions) > 0 {
		used += conv.counter().toolClosingCost()
	} else {
		used += conv.counter().estimateMessage(openai.ChatCompletionMessage{Role: openai.ChatMessageRoleUser, Content: finalAnswerInstruction})
	}
	if used > limit {
		return fmt.Errorf("PDF question exceeds the model context budget")
	}
	if options.Evidence != "" {
		history = append(history, evidence)
	}
	history = append(history, original)
	toolStart := len(history)
	toolEnd := toolStart
	remaining := options.MaxCalls
	var guard toolRepeatGuard
	retryingFinalAnswer := false
	finalizing := false
	progress := options.OnProgress
	var live StreamCallback
	if progress != nil {
		live = callback
	}
	for {
		if !finalizing && len(definitions) > 0 && (remaining <= 0 || used >= limit-512) {
			finalizing = true
			history = append(history, openai.ChatCompletionMessage{Role: openai.ChatMessageRoleUser, Content: toolLimitInstruction})
			if progress != nil {
				progress(ToolStreamProgress{Phase: ToolStreamFinalizing})
			}
		}
		req := openai.ChatCompletionRequest{
			Model: conv.client.model, Messages: history, MaxTokens: request.MaxTokens,
			Temperature: request.Temperature, TopP: request.TopP, Stream: true,
		}
		if !finalizing && !retryingFinalAnswer && remaining > 0 && used < limit-512 {
			req.Tools = definitions
		}
		reply, err := conv.receiveToolRound(ctx, req, live, progress)
		if err != nil {
			return err
		}
		if err := reply.finishError(); err != nil {
			return err
		}
		if finalizing && (len(reply.ToolCalls) > 0 || strings.TrimSpace(reply.Content) == "" || malformedToolOutput(reply.Content)) {
			if progress != nil {
				progress(ToolStreamProgress{Phase: ToolStreamFinalizing, DiscardText: true})
			}
			if !retryingFinalAnswer {
				retryingFinalAnswer = true
				history = append(history, openai.ChatCompletionMessage{Role: openai.ChatMessageRoleUser, Content: finalAnswerInstruction})
				continue
			}
			if len(reply.ToolCalls) == 0 && strings.TrimSpace(reply.Content) == "" {
				return ErrEmptyStreamAnswer
			}
			reply = streamRound{ChatCompletionMessage: openai.ChatCompletionMessage{Role: openai.ChatMessageRoleAssistant, Content: toolLimitFallback}}
			// The fallback did not arrive through the model stream.
			if live != nil {
				if err := callback(reply.Content); err != nil {
					return err
				}
			}
		}
		if len(reply.ToolCalls) == 0 && strings.TrimSpace(reply.Content) == "" {
			if retryingFinalAnswer {
				return ErrEmptyStreamAnswer
			}
			retryingFinalAnswer = true
			if progress != nil {
				progress(ToolStreamProgress{Phase: ToolStreamRetrying, DiscardText: true})
			}
			history = append(history, openai.ChatCompletionMessage{Role: openai.ChatMessageRoleUser, Content: finalAnswerInstruction})
			continue
		}
		if malformedToolOutput(reply.Content) {
			if retryingFinalAnswer {
				if progress != nil {
					progress(ToolStreamProgress{DiscardText: true})
				}
				return errMalformedToolOutput
			}
			retryingFinalAnswer = true
			if progress != nil {
				progress(ToolStreamProgress{Phase: ToolStreamRetrying, DiscardText: true})
			}
			instruction := openai.ChatCompletionMessage{Role: openai.ChatMessageRoleUser, Content: finalAnswerInstruction}
			if used+conv.counter().estimateMessage(instruction) <= limit {
				history = append(history, instruction)
			}
			continue
		}
		if retryingFinalAnswer && len(reply.ToolCalls) > 0 {
			return errMalformedToolOutput
		}
		if len(reply.ToolCalls) == 0 {
			if live == nil && reply.Content != "" {
				if err := callback(reply.Content); err != nil {
					return err
				}
			}
			conv.commitTurn(conversationTurn{
				Evidence:     options.Evidence,
				User:         original,
				ToolMessages: history[toolStart:toolEnd],
				Assistant:    reply.ChatCompletionMessage,
			})
			reply.reportStatus(ctx)
			return nil
		}
		if len(req.Tools) == 0 {
			finalizing = true
			retryingFinalAnswer = true
			history = append(history, openai.ChatCompletionMessage{Role: openai.ChatMessageRoleUser, Content: finalAnswerInstruction})
			if progress != nil {
				progress(ToolStreamProgress{Phase: ToolStreamFinalizing, DiscardText: true})
			}
			continue
		}
		if progress != nil {
			progress(ToolStreamProgress{Phase: ToolStreamCalling, DiscardText: true, Narration: strings.TrimSpace(reply.Content)})
		}
		history = append(history, reply.ChatCompletionMessage)
		serialized, _ := json.Marshal(reply.ChatCompletionMessage)
		used += conv.counter()(string(serialized))
		var images []openai.ChatCompletionMessage
		for index, call := range reply.ToolCalls {
			if err := ctx.Err(); err != nil {
				return err
			}
			allowance := max(0, (limit-used-128)/(len(reply.ToolCalls)-index))
			tool, available := selected[call.Function.Name]
			result := ToolResult{Text: "Tool unavailable or invalid arguments"}
			canExecute := remaining > 0
			if canExecute {
				remaining--
			} else {
				result.Text = toolLimitResult
			}
			if canExecute && available && json.Valid([]byte(call.Function.Arguments)) {
				arguments := json.RawMessage(call.Function.Arguments)
				if progress != nil {
					progress(ToolStreamProgress{Phase: ToolStreamReading, Calls: options.MaxCalls - remaining, MaxCalls: options.MaxCalls, ToolName: tool.Name, Arguments: arguments})
				}
				if options.GuardRepeats && guard.repeated(tool.Name, arguments) {
					result.Text = "Repeated identical tool request skipped. Use earlier results or change the arguments."
					// A fourth identical request ignored the warning. Close the loop.
					if guard.count >= 4 {
						remaining = 0
					}
				} else {
					result, err = tool.Run(context.WithValue(ctx, toolBudgetKey{}, allowance), arguments)
				}
				if err != nil {
					result = ToolResult{Text: err.Error()}
				}
			}
			if result.Image != "" && allowance >= 1024 {
				builder := NewMessageBuilder()
				builder.AddText("Image for tool call " + call.ID)
				builder.AddImageBase64(result.Image)
				image := builder.Build()
				imageCost := max(1024, conv.counter().estimateMessage(image))
				if imageCost < allowance {
					images = append(images, image)
					used += imageCost
					allowance -= imageCost
				}
			}
			if conv.counter()(result.Text) > allowance {
				runes := []rune(result.Text)
				result.Text = string(runes[:min(len(runes), allowance)]) + " [truncated]"
			}
			history = append(history, openai.ChatCompletionMessage{Role: openai.ChatMessageRoleTool, ToolCallID: call.ID, Content: result.Text})
			used += conv.counter()(result.Text) + 16
		}
		if used > limit {
			return fmt.Errorf("tool calls exceeded the model context budget")
		}
		history = append(history, images...)
		toolEnd = len(history)
		if progress != nil {
			progress(ToolStreamProgress{Phase: ToolStreamWaiting})
		}
	}
}

func (conv *Conversation) receiveToolRound(ctx context.Context, req openai.ChatCompletionRequest, live StreamCallback, progress func(ToolStreamProgress)) (streamRound, error) {
	reply := streamRound{ChatCompletionMessage: openai.ChatCompletionMessage{Role: openai.ChatMessageRoleAssistant}}
	watch := watchFor(ctx)
	defer watch.end()
	boundary := streamBoundary{}
	stream, err := conv.openObservedStream(context.WithValue(ctx, streamBoundaryKey{}, &boundary), req)
	if err != nil {
		return reply, err
	}
	defer stream.Close()

	calls := make(map[int]openai.ToolCall)
	var content, reasoning strings.Builder
	reportedThinking := false
	visible, _ := ctx.Value(visibleReasoningKey{}).(func(string))
	hasReasoning := false
	var output toolOutput
	var usage *openai.Usage
	for {
		response, err := stream.Recv()
		if (errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)) && ctx.Err() == nil {
			reply.interrupted = (boundary.observed && !boundary.done && reply.finish == "") || errors.Is(err, io.ErrUnexpectedEOF)
			break
		}
		if err != nil {
			return reply, err
		}
		if response.Usage != nil {
			usage = response.Usage
		}
		if len(response.Choices) == 0 {
			watch.activity(streamActivity{})
			continue
		}
		choice := response.Choices[0]
		if choice.FinishReason != "" && choice.FinishReason != openai.FinishReasonNull {
			reply.finish = choice.FinishReason
		}
		delta := choice.Delta
		watch.activity(streamActivity{reasoning: delta.ReasoningContent != "", content: strings.TrimSpace(delta.Content) != "", tool: len(delta.ToolCalls) > 0})
		if delta.ReasoningContent != "" {
			hasReasoning = true
			if visible != nil {
				visible(delta.ReasoningContent)
			}
		}
		// A silent connection alone is not a reasoning signal.
		if visible == nil && progress != nil && !reportedThinking && delta.ReasoningContent != "" && content.Len() == 0 && len(calls) == 0 {
			reportedThinking = true
			progress(ToolStreamProgress{Phase: ToolStreamThinking})
		}
		content.WriteString(delta.Content)
		if conv.client.reasoningSource != "" {
			reasoning.WriteString(delta.ReasoningContent)
		}
		if live != nil && len(calls) == 0 && len(delta.ToolCalls) == 0 {
			if err := output.push(delta.Content, live); err != nil {
				return reply, err
			}
		}
		for _, part := range delta.ToolCalls {
			index := 0
			if part.Index != nil {
				index = *part.Index
			}
			call := calls[index]
			call.Type = openai.ToolTypeFunction
			if part.ID != "" {
				call.ID = part.ID
			}
			call.Function.Name += part.Function.Name
			call.Function.Arguments += part.Function.Arguments
			calls[index] = call
		}
	}
	if observer := requestObserver(ctx); observer.OnUsage != nil {
		observer.OnUsage(usage)
	}
	reply.Content = content.String()
	exhausted := reply.finish == openai.FinishReasonLength ||
		(usage != nil && req.MaxTokens > 0 && usage.CompletionTokens >= req.MaxTokens)
	if len(calls) == 0 && strings.TrimSpace(reply.Content) == "" && exhausted {
		if hasReasoning || (usage != nil && usage.CompletionTokensDetails != nil && usage.CompletionTokensDetails.ReasoningTokens > 0) {
			return reply, ErrReasoningLimit
		}
		return reply, ErrOutputLimit
	}
	reply.ReasoningContent = reasoning.String()
	if live != nil && len(calls) == 0 && !malformedToolOutput(reply.Content) && output.pending != "" {
		if err := live(output.pending); err != nil {
			return reply, err
		}
	}
	indexes := make([]int, 0, len(calls))
	for index := range calls {
		indexes = append(indexes, index)
	}
	sort.Ints(indexes)
	seen := make(map[string]bool)
	for _, index := range indexes {
		call := calls[index]
		if call.ID == "" || seen[call.ID] {
			return reply, fmt.Errorf("invalid tool call ID")
		}
		seen[call.ID] = true
		reply.ToolCalls = append(reply.ToolCalls, call)
	}
	return reply, nil
}
