package llmkit

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestFixedSystemPromptSurvivesSummaryLifecycle(t *testing.T) {
	client := &Client{}
	base := client.NewConversation()
	base.SetSystemPrompt("Application instructions")
	conv := NewBudgetConversation(base)
	if conv.historyWithSystem()[0].Content != "Application instructions" {
		t.Fatal("wrapping an existing conversation lost application instructions")
	}
	conv.commitTurn(conversationTurn{})
	conv.saveCompaction(1, "Summary content")
	if conv.SystemPrompt.Content != "Application instructions" {
		t.Fatal("summary update replaced fixed instructions")
	}
	saved, err := conv.ExportJSON()
	if err != nil {
		t.Fatal(err)
	}
	restored := client.NewBudgetConversation()
	if err := restored.ImportJSON(saved); err != nil {
		t.Fatal(err)
	}
	system := restored.historyWithSystem()[0].Content
	if strings.Count(system, "Application instructions") != 1 || !strings.Contains(system, "Summary content") {
		t.Fatalf("incorrect restored system message: %s", system)
	}
	restored.SetSystemPrompt("Updated application instructions")
	if !strings.Contains(restored.historyWithSystem()[0].Content, "Summary content") {
		t.Fatal("replacing fixed instructions removed the summary")
	}
	restored.SetSystemPrompt("")
	if strings.Contains(restored.historyWithSystem()[0].Content, "Application instructions") || !strings.Contains(restored.historyWithSystem()[0].Content, "Summary content") {
		t.Fatal("clearing fixed instructions affected the summary")
	}
}

func TestFixedSystemPromptCountsTowardBudget(t *testing.T) {
	conv := (&Client{}).NewBudgetConversation()
	before := conv.EstimatedHistoryTokens()
	conv.SetSystemPrompt(strings.Repeat("fixed instructions ", 100))
	if conv.EstimatedHistoryTokens() <= before+500 {
		t.Fatal("fixed instructions are missing from the context estimate")
	}
	conv.SetMaxTokens(100)
	conv.SetContextBudget(500, 4)
	conv.AddText("Question")
	if _, err := conv.Send(context.Background()); err == nil || !strings.Contains(err.Error(), "context budget") {
		t.Fatalf("oversized system instructions should fail before requesting a model: %v", err)
	}
}

func TestLegacySummaryIsNotImportedAsFixedInstructions(t *testing.T) {
	conv := (&Client{}).NewBudgetConversation()
	snapshot := budgetConversationJSONSnapshot{
		conversationJSONSnapshot: conv.conversationSnapshot(),
		Summary:                  "Legacy summary",
	}
	// Reproduce the old format where the rendered summary occupied system_prompt.
	conv.SetSystemPrompt(legacySystemPrompt(snapshot.Summary))
	snapshot.SystemPrompt = conv.SystemPrompt
	data, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.ImportJSON(string(data)); err != nil {
		t.Fatal(err)
	}
	if conv.SystemPrompt != nil || strings.Count(conv.historyWithSystem()[0].Content, "Legacy summary") != 1 {
		t.Fatal("legacy summary was duplicated as fixed instructions")
	}
}

func TestEmptyStateHasNoSystemMessage(t *testing.T) {
	conv := (&Client{}).NewBudgetConversation()
	if conv.systemMessage() != nil || conv.EstimatedHistoryTokens() != 0 {
		t.Fatal("unexpected initial system prompt")
	}
	payload, _ := json.Marshal(budgetConversationJSONSnapshot{conversationJSONSnapshot: conv.conversationSnapshot(), Summary: legacyEmptyState})
	if err := conv.ImportJSON(string(payload)); err != nil || conv.systemMessage() != nil {
		t.Fatal("empty legacy state injected", err)
	}
}
