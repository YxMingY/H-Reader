package llmkit

import (
	"context"
	"encoding/json"
	"errors"
)

// WindowConversation sends recent complete turns within its configured window.
type WindowConversation struct {
	*Conversation
	windowSize int
	budget     int
}

type windowConversationSnapshot struct {
	conversationJSONSnapshot
	WindowSize *int `json:"window_size"`
}

// SetWindowSize limits requests to the latest rounds. Zero sends no history.
func (w *WindowConversation) SetWindowSize(rounds int) {
	w.windowSize = max(0, rounds)
}

// SetContextBudget sets the total estimated token limit, including output.
// A non-positive limit disables token-based trimming.
func (w *WindowConversation) SetContextBudget(limit int) {
	w.budget = limit
}

func (w *WindowConversation) Chat(ctx context.Context) (string, error) {
	return w.Send(ctx)
}

func (w *WindowConversation) Send(ctx context.Context) (string, error) {
	var reply string
	err := w.sendWindowed(0, func(conv *Conversation) error {
		var err error
		reply, err = conv.Send(ctx)
		return err
	})
	return reply, err
}

func (w *WindowConversation) SendStream(ctx context.Context, callback StreamCallback) error {
	return w.sendWindowed(0, func(conv *Conversation) error { return conv.SendStream(ctx, callback) })
}

// SendToolStream applies the recent-turn window before running the shared tool loop.
func (w *WindowConversation) SendToolStream(ctx context.Context, options ToolStreamOptions, callback StreamCallback) error {
	options = w.withHistoryTool(options)
	extra, err := w.counter().toolInputOverhead(options, true)
	if err != nil {
		return err
	}
	return w.sendWindowed(extra, func(conv *Conversation) error {
		return conv.sendToolStream(ctx, options, w.budget, callback)
	})
}

func (w *WindowConversation) ExportJSON() (string, error) {
	data, err := json.Marshal(windowConversationSnapshot{
		conversationJSONSnapshot: w.conversationSnapshot(),
		WindowSize:               &w.windowSize,
	})
	return string(data), err
}

func (w *WindowConversation) ImportJSON(data string) error {
	data, _, err := MigrateConversationJSON(data)
	if err != nil {
		return err
	}
	var snapshot windowConversationSnapshot
	if err := json.Unmarshal([]byte(data), &snapshot); err != nil {
		return err
	}
	if snapshot.WindowSize == nil {
		return errors.New("window conversation state requires window_size")
	}
	if err := w.applyConversationSnapshot(snapshot.conversationJSONSnapshot); err != nil {
		return err
	}
	w.MaxHistory = 0
	w.SetWindowSize(*snapshot.WindowSize)
	return nil
}

func (w *WindowConversation) sendWindowed(extra int, send func(*Conversation) error) error {
	if w.CurrentMsg == nil || len(w.CurrentMsg.parts) == 0 {
		return errors.New("current message is empty")
	}
	conv := *w.Conversation
	start := len(w.turns)
	size := w.counter().estimateMessage(w.CurrentMsg.Build()) + 8 + extra
	if system := conv.systemMessage(); system != nil {
		size += w.counter().estimateMessage(*system)
	}
	limit := w.budget - conv.currentRequestOptions().MaxTokens
	limit -= safetyMargin(limit)
	if w.budget > 0 && size > limit {
		return errors.New("current input exceeds the context budget; shorten the message")
	}
	for rounds := 0; rounds < w.windowSize && start > 0; rounds++ {
		size += w.estimateHistory(start-1, start)
		if w.budget > 0 && size > limit {
			break
		}
		start--
	}
	return w.Conversation.sendWithHistory(conv, start, send)
}
