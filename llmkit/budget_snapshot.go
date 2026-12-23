package llmkit

import (
	"encoding/json"
	"strings"
)

// The legacy JSON names are also used by SQLite chat_states, backups and peers.
const maxSummarySnapshots = 50

type summarySnapshot struct {
	TurnCount int    `json:"turn_count"`
	Summary   string `json:"trace_state"`
}
type budgetConversationJSONSnapshot struct {
	conversationJSONSnapshot
	Covered        int               `json:"summary_covered_turns,omitempty"`
	Summary        string            `json:"trace,omitempty"`
	SummaryHistory []summarySnapshot `json:"trace_history,omitempty"`
}

func (t *BudgetConversation) addSummarySnapshot(end int, summary string) {
	t.summaryHistory = append(t.summaryHistory, summarySnapshot{end, summary})
	if n := len(t.summaryHistory) - maxSummarySnapshots; n > 0 {
		t.summaryHistory = t.summaryHistory[n:]
	}
}

func (t *BudgetConversation) ExportJSON() (string, error) {
	b, err := json.Marshal(budgetConversationJSONSnapshot{
		conversationJSONSnapshot: t.conversationSnapshot(),
		Covered:                  t.covered, Summary: t.summary, SummaryHistory: t.summaryHistory,
	})
	return string(b), err
}

// Match the previous generated system message exactly. Never strip a caller's
// own prompt just because it contains a similar phrase.
const legacyEmptyState = `
[TRACE_STATE]
Topic:
Path:
-
Stage:
Progress:
-
Open Questions:
Constraints:
[/TRACE_STATE]
`

func legacySystemPrompt(traceState string) string {
	return `
你是一个学习辅助 AI，与用户进行正常对话。

下面的 TRACE_STATE 是【系统内部维护的学习导航状态】：
- 用于帮助你判断当前学习阶段与讲解方向
- 不是用户输入的一部分
- 不是对话内容

严格规则：
- 回答时【绝不能】复述、解释或提及 TRACE_STATE
- 不要以任何形式输出其中的字段或内容
- 仅将其作为“隐含背景”来决定如何回答用户
- 用户只应看到自然、连贯的正常回答

` + traceState
}

func compatibleSummary(s string) string {
	if strings.Join(strings.Fields(s), " ") == strings.Join(strings.Fields(legacyEmptyState), " ") {
		return ""
	}
	return s
}

func (t *BudgetConversation) ImportJSON(data string) error {
	data, _, err := MigrateConversationJSON(data)
	if err != nil {
		return err
	}
	var state budgetConversationJSONSnapshot
	if err = json.Unmarshal([]byte(data), &state); err != nil {
		return err
	}
	if state.SystemPrompt != nil && state.SystemPrompt.Content == legacySystemPrompt(state.Summary) {
		state.SystemPrompt = nil
	}
	if err = t.applyConversationSnapshot(state.conversationJSONSnapshot); err != nil {
		return err
	}
	t.covered, t.summary = state.Covered, compatibleSummary(state.Summary)
	if t.covered < 0 || t.covered > len(t.turns) || t.summary == "" {
		t.covered = 0
	}
	t.summaryHistory = nil
	for _, snap := range state.SummaryHistory {
		if snap.TurnCount >= 0 && snap.TurnCount <= len(t.turns) {
			t.addSummarySnapshot(snap.TurnCount, compatibleSummary(snap.Summary))
		}
	}
	t.setSystemSummary(summaryBackground(t.summary))
	return nil
}

// A rollback must never leave information from removed turns in the summary.
func (t *BudgetConversation) RollbackMessages(n int) int {
	removed := t.Conversation.RollbackMessages(n)
	if removed == 0 {
		return 0
	}
	keep := t.summaryHistory[:0]
	for _, snap := range t.summaryHistory {
		if snap.TurnCount <= len(t.turns) {
			keep = append(keep, snap)
		}
	}
	t.summaryHistory = keep
	if t.covered > 0 && t.covered <= len(t.turns) {
		return removed
	}
	wasCovered := t.covered > 0
	t.covered, t.summary = 0, ""
	for i := len(keep) - 1; i >= 0; i-- {
		if keep[i].Summary != "" {
			t.summary = keep[i].Summary
			if wasCovered {
				t.covered = keep[i].TurnCount
			}
			break
		}
	}
	t.setSystemSummary(summaryBackground(t.summary))
	return removed
}
