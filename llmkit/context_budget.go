package llmkit

import (
	"context"
	"errors"
	"fmt"

	openai "github.com/sashabaranov/go-openai"
)

// SetContextBudget enables budget-based compaction. The limit includes the
// configured output reservation. Configure it again after loading a session.
func (t *BudgetConversation) SetContextBudget(limit, protectedRounds int) {
	t.budget = limit
	t.protected = max(1, protectedRounds)
	if t.budget > 0 {
		t.MaxHistory = 0
	}
}

// EstimatedHistoryTokens is the model input estimate before adding the next draft.
func (t *BudgetConversation) EstimatedHistoryTokens() int {
	return t.systemPromptSize(t.summary) + t.estimateHistory(t.covered, len(t.turns))
}

func (t *BudgetConversation) systemPromptSize(summary string) int {
	conv := *t.Conversation
	conv.setSystemSummary(summaryBackground(summary))
	if system := conv.systemMessage(); system != nil {
		return t.counter().estimateMessage(*system)
	}
	return 0
}

// EstimatedToolInputTokens includes the evidence and tool definitions.
func (t *BudgetConversation) EstimatedToolInputTokens(options ToolStreamOptions) (int, error) {
	return t.counter().toolInputOverhead(t.withHistoryTool(options), false)
}

// estimateMessage uses a conservative text heuristic and a fixed image allowance.
// Provider-side counts depend on the model and image dimensions.
func (count tokenCounter) estimateMessage(message openai.ChatCompletionMessage) int {
	size := 8 + count(message.Content)
	for _, part := range message.MultiContent {
		size += count(part.Text)
		if part.ImageURL != nil {
			size += 1536
		}
	}
	return size
}

// ContextPreview reports estimated request contents without unused reservations.
// Compaction eligibility still includes the same reservations as sending.
type ContextPreview struct {
	Breakdown     InputBreakdown `json:"breakdown"`
	SafetyTokens  int            `json:"safetyTokens"`
	ToolReserve   int            `json:"toolReserve"`
	InputTokens   int            `json:"inputTokens"`
	WillCompact   bool           `json:"willCompact"`
	InputTooLarge bool           `json:"inputTooLarge"`
}

type contextPlan struct {
	ContextPreview
	end           int
	size          int
	summaryTokens int
}

// PreviewInput performs no model requests and does not modify history.
func (t *BudgetConversation) PreviewInput(options *ToolStreamOptions) (ContextPreview, error) {
	extra, reservation := 0, 0
	if options != nil {
		var err error
		extra, reservation, err = t.counter().toolInputCosts(t.withHistoryTool(*options))
		if err != nil {
			return ContextPreview{}, err
		}
	}
	plan, err := t.planContext(extra + reservation)
	plan.InputTokens = max(0, plan.InputTokens-reservation)
	plan.InputTooLarge = err != nil
	plan.ToolReserve = reservation
	plan.SafetyTokens = safetyMargin(t.budget - t.currentRequestOptions().MaxTokens)
	plan.Breakdown = t.breakdown(options, extra)
	return plan.ContextPreview, nil
}

func (t *BudgetConversation) inputLimit() int {
	options := t.RequestOptions
	if options == nil {
		options = DefaultOptions()
	}
	limit := t.budget - options.MaxTokens
	return limit - safetyMargin(limit)
}

func (t *BudgetConversation) summaryOverhead() int {
	return t.systemPromptSize("x") - t.systemPromptSize("") - t.counter()("x")
}

func desiredSummaryTokens(sourceTokens int) int {
	return min(4096, max(512, (sourceTokens+19)/20))
}

func (t *BudgetConversation) planContext(extra int) (contextPlan, error) {
	if t.CurrentMsg == nil || len(t.CurrentMsg.parts) == 0 {
		return contextPlan{}, fmt.Errorf("current message is empty")
	}
	fixed := t.counter().estimateMessage(t.CurrentMsg.Build()) + 8 + extra + t.systemPromptSize("")
	return t.planCompaction(fixed, false)
}

func (t *BudgetConversation) planCompaction(fixed int, manual bool) (contextPlan, error) {
	limit, overhead := t.inputLimit(), t.summaryOverhead()
	end := t.covered
	suffix := t.estimateHistory(end, len(t.turns))
	bare := fixed + suffix
	initial := bare + t.systemPromptSize(t.summary) - t.systemPromptSize("")
	plan := contextPlan{ContextPreview: ContextPreview{InputTokens: initial}, end: end, size: initial}
	if !manual && initial <= limit {
		return plan, nil
	}
	if fixed >= limit {
		return plan, fmt.Errorf("current input exceeds the context budget; shorten the message")
	}
	// Reserve space for the new summary as we choose the oldest complete turns.
	// Protected turns are only removed when there is insufficient actual space.
	target := limit * 3 / 4
	source := t.counter()(t.summary)
	olderEnd := max(end, len(t.turns)-t.protected)
	for end < olderEnd && (manual || bare+overhead+desiredSummaryTokens(source) > target) {
		cost := t.estimateHistory(end, end+1)
		bare -= cost
		source += cost
		end++
	}
	for end < len(t.turns) && bare+overhead+1 > limit {
		cost := t.estimateHistory(end, end+1)
		bare -= cost
		source += cost
		end++
	}
	if end == t.covered && (manual || t.summary == "") {
		if manual {
			return plan, nil
		}
		return plan, fmt.Errorf("conversation exceeds the context budget; shorten the message")
	}
	available := limit - bare - overhead
	if available <= 0 {
		return plan, fmt.Errorf("conversation exceeds the context budget; shorten the message")
	}
	plan.end = end
	plan.summaryTokens = min(available, desiredSummaryTokens(source))
	plan.size = bare + overhead + plan.summaryTokens
	plan.WillCompact = true
	return plan, nil
}

func (t *BudgetConversation) sendBudgeted(ctx context.Context, extra int, send func(*Conversation) error) error {
	plan, err := t.planContext(extra)
	if err != nil {
		return err
	}
	summary := t.summary
	if plan.WillCompact {
		summary, err = t.summarizeHistory(ctx, summary, t.covered, plan.end, plan.summaryTokens)
		if err != nil {
			return err
		}
		actual := plan.size - plan.summaryTokens - t.summaryOverhead() + t.systemPromptSize(summary) - t.systemPromptSize("")
		if actual > t.inputLimit() {
			return fmt.Errorf("compacted conversation exceeds the context budget; shorten the message")
		}
	}
	conv := *t.Conversation
	conv.setSystemSummary(summaryBackground(summary))
	if err := t.Conversation.sendWithHistory(conv, plan.end, func(request *Conversation) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := send(request); err != nil {
			return err
		}
		return ctx.Err()
	}); err != nil {
		return err
	}
	t.saveCompaction(plan.end, summary)
	return nil
}

// CompactHistory summarizes eligible older turns without sending a user
// message. It reports whether the saved summary changed.
func (t *BudgetConversation) CompactHistory(ctx context.Context) (bool, error) {
	if t.budget <= 0 {
		return false, errors.New("manual compaction requires budget-based compaction mode")
	}
	if len(t.turns)-t.protected <= t.covered {
		return false, nil
	}
	fixed := t.systemPromptSize("") + 8
	if t.CurrentMsg != nil && len(t.CurrentMsg.parts) > 0 {
		fixed += t.counter().estimateMessage(t.CurrentMsg.Build())
	}
	plan, err := t.planCompaction(fixed, true)
	if err != nil || !plan.WillCompact {
		return false, err
	}
	summary, err := t.summarizeHistory(ctx, t.summary, t.covered, plan.end, plan.summaryTokens)
	if err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	t.saveCompaction(plan.end, summary)
	return true, nil
}

func (t *BudgetConversation) saveCompaction(end int, summary string) {
	if end != t.covered || summary != t.summary {
		t.covered, t.summary = end, summary
		t.setSystemSummary(summaryBackground(summary))
		t.addSummarySnapshot(end, summary)
	}
}
