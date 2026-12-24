package llmkit

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	openai "github.com/sashabaranov/go-openai"
)

func (conv *Conversation) expandHistory(start, end int) []openai.ChatCompletionMessage {
	messages := make([]openai.ChatCompletionMessage, 0, 2*(end-start))
	for _, turn := range conv.turns[start:end] {
		if turn.Evidence != "" {
			messages = append(messages, openai.ChatCompletionMessage{
				Role: openai.ChatMessageRoleUser, Content: turn.Evidence,
			})
		}
		messages = append(messages, turn.User)
		start := len(messages)
		// Providers that retain reasoning can reject tool-call messages from
		// older conversations or another model when reasoning is missing.
		if conv.client.reasoningSource == "" || turn.ReasoningSource == conv.client.reasoningSource {
			messages = append(messages, turn.ToolMessages...)
		}
		messages = append(messages, turn.Assistant)
		if turn.ReasoningSource != conv.client.reasoningSource || conv.client.reasoningSource == "" {
			for i := start; i < len(messages); i++ {
				messages[i].ReasoningContent = ""
			}
		}
	}
	return messages
}

func (conv *Conversation) estimateHistory(start, end int) int {
	total := 0
	for _, message := range conv.expandHistory(start, end) {
		total += conv.counter().estimateToolMessage(message)
	}
	return total
}

func (count tokenCounter) estimateToolMessage(message openai.ChatCompletionMessage) int {
	size := count.estimateMessage(message) + count(message.ReasoningContent)
	for _, call := range message.ToolCalls {
		size += 16 + count(call.ID) + count(call.Function.Name) + count(call.Function.Arguments)
	}
	return size
}

func (count tokenCounter) toolInputOverhead(options ToolStreamOptions, reserve bool) (int, error) {
	input, reservation, err := count.toolInputCosts(options)
	if reserve {
		input += reservation
	}
	return input, err
}

func (count tokenCounter) toolClosingCost() int {
	return count.estimateMessage(openai.ChatCompletionMessage{Role: openai.ChatMessageRoleUser, Content: toolLimitInstruction}) +
		count.estimateMessage(openai.ChatCompletionMessage{Role: openai.ChatMessageRoleUser, Content: finalAnswerInstruction})
}

// Keep unused result capacity separate from the estimated request contents.
func (count tokenCounter) toolInputCosts(options ToolStreamOptions) (input, reservation int, err error) {
	definitions, _, err := options.Registry.selectTools(options.Allowed)
	if err != nil {
		return 0, 0, err
	}
	cost := 8 + count(options.Evidence)
	for _, definition := range definitions {
		encoded, _ := json.Marshal(definition)
		cost += count(string(encoded))
	}
	if len(definitions) > 0 {
		reservation = count.toolClosingCost()
		if options.MaxCalls > 0 {
			reservation += 1024 // Leave room for the first tool result.
		}
	}
	return cost, reservation, nil
}

const recallHistoryToolName = "recall_tool_history"

// Bind the recall function before the wrapper selects a slice of model history.
func (conv *Conversation) withHistoryTool(options ToolStreamOptions) ToolStreamOptions {
	if !options.RecallHistory || !slices.ContainsFunc(conv.turns, func(turn conversationTurn) bool { return turn.Evidence != "" || len(turn.ToolMessages) > 0 }) {
		return options
	}
	registry := make(ToolRegistry, len(options.Registry)+1)
	maps.Copy(registry, options.Registry)
	registry[recallHistoryToolName] = Tool{
		Name:        recallHistoryToolName,
		Description: "Recover tool results from an earlier turn of this conversation. Supply a one-based turn number or a keyword. Omit both to recover the most recent turn with evidence.",
		Parameters:  json.RawMessage(`{"type":"object","properties":{"turn":{"type":"integer","minimum":1},"query":{"type":"string"},"image":{"type":"boolean","description":"Include a saved screenshot only when needed"}},"additionalProperties":false}`),
		Run: func(ctx context.Context, args json.RawMessage) (ToolResult, error) {
			result, err := conv.recallToolHistory(ctx, args)
			if !options.RecallImages {
				result.Image = ""
			}
			return result, err
		},
	}
	options.Registry = registry
	options.Allowed = append(append([]string(nil), options.Allowed...), recallHistoryToolName)
	return options
}

func (conv *Conversation) recallToolHistory(ctx context.Context, raw json.RawMessage) (ToolResult, error) {
	var args struct {
		Turn  int
		Query string
		Image bool
	}
	if err := json.Unmarshal(raw, &args); err != nil || args.Turn < 0 || len(args.Query) > 200 {
		return ToolResult{}, fmt.Errorf("invalid conversation history lookup")
	}

	query := strings.ToLower(strings.TrimSpace(args.Query))
	for index := len(conv.turns) - 1; index >= 0; index-- {
		if err := ctx.Err(); err != nil {
			return ToolResult{}, err
		}
		turn := conv.turns[index]
		if (turn.Evidence == "" && len(turn.ToolMessages) == 0) || (args.Turn != 0 && args.Turn != index+1) {
			continue
		}
		var content strings.Builder
		fmt.Fprintf(&content, "Conversation turn %d\n%s\n", index+1, turn.Evidence)
		var image string
		for _, message := range turn.ToolMessages {
			if message.Role == openai.ChatMessageRoleTool {
				fmt.Fprintln(&content, message.Content)
			}
			for _, call := range message.ToolCalls {
				if call.Function.Name != recallHistoryToolName {
					fmt.Fprintf(&content, "%s %s\n", call.Function.Name, call.Function.Arguments)
				}
			}
			for _, part := range message.MultiContent {
				if args.Image && image == "" && part.ImageURL != nil {
					image = part.ImageURL.URL
				}
			}
		}
		text := content.String()
		if query != "" && !strings.Contains(strings.ToLower(text), query) &&
			!strings.Contains(strings.ToLower(turn.User.Content), query) {
			continue
		}
		return ToolResult{Text: text, Image: image}, nil
	}
	return ToolResult{Text: "No matching saved tool evidence in this conversation."}, nil
}
