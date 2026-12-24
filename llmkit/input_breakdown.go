package llmkit

import openai "github.com/sashabaranov/go-openai"

type InputBreakdown struct {
	System   int `json:"system"`
	Document int `json:"document"`
	Tools    int `json:"tools"`
	History  int `json:"history"`
	Summary  int `json:"summary"`
	Evidence int `json:"evidence"`
	Images   int `json:"images"`
	Draft    int `json:"draft"`
	Framing  int `json:"framing"`
}

func (t *BudgetConversation) TextTokens(text string) int { return t.counter()(text) }
func (t *BudgetConversation) breakdown(options *ToolStreamOptions, extra int) InputBreakdown {
	count := t.counter()
	b := InputBreakdown{Framing: 16}
	if size := t.systemPromptSize(""); size > 0 {
		b.System = size - 8
		b.Framing += 8
	}
	b.Summary = t.systemPromptSize(t.summary) - t.systemPromptSize("")
	if options != nil {
		b.Framing += 8
		b.Evidence = count(options.Evidence)
		b.Tools = extra - b.Evidence - 8
	}
	add := func(message openai.ChatCompletionMessage, dest *int) {
		size := count.estimateToolMessage(message)
		for _, part := range message.MultiContent {
			if part.ImageURL != nil {
				size -= 1536
				b.Images += 1536
			}
		}
		*dest += size
	}
	if t.CurrentMsg != nil {
		add(t.CurrentMsg.Build(), &b.Draft)
		b.Draft -= 8
	}
	for _, turn := range t.turns[t.covered:] {
		add(turn.User, &b.History)
		add(turn.Assistant, &b.History)
		if turn.Evidence != "" {
			b.Evidence += 8 + count(turn.Evidence)
		}
		for _, message := range turn.ToolMessages {
			add(message, &b.Evidence)
		}
	}
	return b
}
