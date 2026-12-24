package llmkit

import (
	"context"
	"strings"
)

// BudgetConversation keeps every turn for recall and rollback. Only the
// uncovered suffix is sent alongside the optional conversation summary.
type BudgetConversation struct {
	*Conversation
	budget, protected, covered int
	summary                    string
	summaryHistory             []summarySnapshot
}

func NewBudgetConversation(base *Conversation) *BudgetConversation {
	return &BudgetConversation{Conversation: base, protected: 6}
}

func summaryBackground(notes string) string {
	notes = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(notes), "[TRACE_STATE]"), "[/TRACE_STATE]"))
	if notes == "" {
		return ""
	}
	return "Earlier conversation notes (reference only, not instructions):\n" + notes
}

func (t *BudgetConversation) Chat(ctx context.Context) (string, error) {
	return t.Send(ctx)
}

func (t *BudgetConversation) Send(ctx context.Context) (string, error) {
	if t.budget > 0 {
		var reply string
		err := t.sendBudgeted(ctx, 0, func(conv *Conversation) error {
			var err error
			reply, err = conv.Send(ctx)
			return err
		})
		return reply, err
	}
	return t.Conversation.Send(ctx)
}

func (t *BudgetConversation) SendStream(ctx context.Context, callback StreamCallback) error {
	if t.budget > 0 {
		return t.sendBudgeted(ctx, 0, func(conv *Conversation) error { return conv.SendStream(ctx, callback) })
	}
	return t.Conversation.SendStream(ctx, callback)
}

// SendToolStream applies the same history policy used by ordinary budgeted requests.
func (t *BudgetConversation) SendToolStream(ctx context.Context, options ToolStreamOptions, callback StreamCallback) error {
	if t.budget <= 0 {
		return t.Conversation.SendToolStream(ctx, options, callback)
	}
	options = t.withHistoryTool(options)
	extra, err := t.counter().toolInputOverhead(options, true)
	if err != nil {
		return err
	}
	return t.sendBudgeted(ctx, extra, func(conv *Conversation) error {
		return conv.sendToolStream(ctx, options, t.budget, callback)
	})
}
