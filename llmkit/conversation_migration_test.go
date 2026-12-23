package llmkit

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

const legacyConversation = `{"history":[{"role":"user","content":"question"},{"role":"assistant","content":"answer","reasoning_content":"reason"},{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,YQ=="}}]},{"role":"assistant","content":"image answer"}],"max_history":0,"window_size":6,"trace":"saved summary","summary_covered_messages":2,"trace_history":[{"message_index":2,"trace_state":"saved summary"}],"request_options":{"MaxTokens":1024},"current_parts":[{"type":"text","text":"draft"}]}`

func TestLegacyConversationImportsAcrossPolicies(t *testing.T) {
	client := &Client{}
	for _, policy := range []string{"base", "traced", "window"} {
		t.Run(policy, func(t *testing.T) {
			var conv interface {
				ImportJSON(string) error
				ExportJSON() (string, error)
				RollbackMessages(int) int
			}
			switch policy {
			case "base":
				conv = client.NewConversation()
			case "traced":
				conv = client.NewBudgetConversation()
			case "window":
				conv = client.NewWindowConversation()
			}
			if err := conv.ImportJSON(legacyConversation); err != nil {
				t.Fatal(err)
			}
			saved, err := conv.ExportJSON()
			if err != nil {
				t.Fatal(err)
			}
			var state conversationJSONSnapshot
			if err := json.Unmarshal([]byte(saved), &state); err != nil {
				t.Fatal(err)
			}
			if len(state.Turns) != 2 || state.Turns[0].User.Content != "question" || state.Turns[0].Assistant.Content != "answer" || len(state.Turns[1].User.MultiContent) != 1 || len(state.CurrentParts) != 1 {
				t.Fatal("migration lost messages, image or draft")
			}
			if err := conv.ImportJSON(saved); err != nil {
				t.Fatal(err)
			}
			if conv.RollbackMessages(1) != 1 {
				t.Fatal("rollback failed")
			}
			if traced, ok := conv.(*BudgetConversation); ok {
				if traced.summary != "saved summary" || traced.covered != 1 || traced.summaryHistory[0].TurnCount != 1 {
					t.Fatal("summary or rollback boundary was lost")
				}
			}
		})
	}
}

func TestLegacyMigrationPreservesRawMessagesAndIsIdempotent(t *testing.T) {
	state, changed, err := MigrateConversationJSON(legacyConversation)
	if err != nil || !changed {
		t.Fatalf("migration: %v, changed %v", err, changed)
	}
	var before, after map[string]json.RawMessage
	json.Unmarshal([]byte(legacyConversation), &before)
	json.Unmarshal([]byte(state), &after)
	var history []any
	var turns []map[string]any
	json.Unmarshal(before["history"], &history)
	json.Unmarshal(after["turns"], &turns)
	for i, turn := range turns {
		if !reflect.DeepEqual(turn["user"], history[2*i]) || !reflect.DeepEqual(turn["assistant"], history[2*i+1]) {
			t.Fatal("raw message fields changed")
		}
	}
	if _, found := after["history"]; found {
		t.Fatal("legacy history remains")
	}
	for _, key := range []string{"trace", "current_parts", "request_options", "window_size", "max_history"} {
		if string(before[key]) != string(after[key]) {
			t.Fatalf("lost %s", key)
		}
	}
	again, changed, err := MigrateConversationJSON(state)
	if err != nil || changed || again != state {
		t.Fatal("migration is not idempotent")
	}
}

func TestLegacyMigrationToolMessagesAndBoundaries(t *testing.T) {
	data := `{"history":[{"role":"user","content":"q"},{"role":"assistant","tool_calls":[{"id":"a"}]},{"role":"tool","tool_call_id":"a","content":"result"},{"role":"assistant","content":"a"}],"summary_covered_messages":4,"trace_history":[{"message_index":4,"trace_state":"summary"}]}`
	result, _, err := MigrateConversationJSON(data)
	if err != nil {
		t.Fatal(err)
	}
	var state budgetConversationJSONSnapshot
	if err := json.Unmarshal([]byte(result), &state); err != nil {
		t.Fatal(err)
	}
	if len(state.Turns) != 1 || len(state.Turns[0].ToolMessages) != 2 || state.Covered != 1 || state.SummaryHistory[0].TurnCount != 1 {
		t.Fatal("tool history or boundaries changed")
	}
}

func TestLegacyMigrationClippedFirstTurn(t *testing.T) {
	data := `{"history":[{"role":"assistant","content":"old"},{"role":"user","content":"q"},{"role":"assistant","content":"a"}],"max_history":2,"summary_covered_messages":3,"trace_history":[{"message_index":1},{"message_index":3}]}`
	conv := (&Client{}).NewBudgetConversation()
	if err := conv.ImportJSON(data); err != nil {
		t.Fatal(err)
	}
	if len(conv.turns) != 1 || conv.turns[0].User.Content != "q" || conv.turns[0].Assistant.Content != "a" {
		t.Fatal("lost complete turn after clipped reply")
	}
	if conv.covered != 0 || len(conv.summaryHistory) != 2 || conv.summaryHistory[0].TurnCount != 0 || conv.summaryHistory[1].TurnCount != 1 {
		t.Fatal("incorrect summary boundaries after clipped reply")
	}
}

func TestLegacyMigrationEmptyAndInvalidStates(t *testing.T) {
	for _, data := range []string{`{"history":[]}`, `{"history":null}`} {
		conv := (&Client{}).NewConversation()
		if err := conv.ImportJSON(data); err != nil || len(conv.turns) != 0 {
			t.Fatalf("empty legacy state: %v", err)
		}
	}
	for _, data := range []string{
		`{"history":[{"role":"user"}]}`,
		`{"history":[{"role":"assistant"}]}`,
		`{"history":[{"role":"user"},{"role":"user"}]}`,
		`{"history":{},"trace":"x"}`,
		`{"history":[],"summary_covered_messages":1}`,
		`{"history":[],"trace_history":[{"message_index":1}]}`,
	} {
		if _, _, err := MigrateConversationJSON(data); err == nil {
			t.Fatalf("accepted invalid legacy state: %s", data)
		}
	}
	for _, data := range []string{`{}`, `{"turns":null}`} {
		if err := (&Client{}).NewConversation().ImportJSON(data); err == nil {
			t.Fatal("invalid current state was silently reset")
		}
	}
}

func TestLegacyConversationContinuesAndSavesWithMockModel(t *testing.T) {
	for _, windowed := range []bool{false, true} {
		t.Run(fmt.Sprintf("windowed=%t", windowed), func(t *testing.T) {
			config := openai.DefaultConfig("synthetic-key")
			config.HTTPClient = &http.Client{Transport: toolTestTransport(func(request *http.Request) (*http.Response, error) {
				var body openai.ChatCompletionRequest
				if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
					return nil, err
				}
				foundOld, foundNew := false, false
				for _, message := range body.Messages {
					foundOld = foundOld || message.Content == "question"
					foundNew = foundNew || strings.Contains(message.Content, "follow-up")
					for _, part := range message.MultiContent {
						foundNew = foundNew || strings.Contains(part.Text, "follow-up")
					}
				}
				if !foundOld || !foundNew {
					t.Error("request lost old history or follow-up")
				}
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"new answer"}}]}`))}, nil
			})}
			client := &Client{client: openai.NewClientWithConfig(config), model: "test-model"}
			var conv interface {
				ImportJSON(string) error
				ExportJSON() (string, error)
				AddText(string) *Conversation
				Send(context.Context) (string, error)
			}
			if windowed {
				conv = client.NewWindowConversation()
			} else {
				conv = client.NewBudgetConversation()
			}
			if err := conv.ImportJSON(legacyConversation); err != nil {
				t.Fatal(err)
			}
			conv.AddText("follow-up")
			if answer, err := conv.Send(context.Background()); err != nil || answer != "new answer" {
				t.Fatalf("follow-up failed: %q %v", answer, err)
			}
			saved, err := conv.ExportJSON()
			if err != nil {
				t.Fatal(err)
			}
			var snapshot conversationJSONSnapshot
			json.Unmarshal([]byte(saved), &snapshot)
			if len(snapshot.Turns) != 3 || snapshot.Turns[2].Assistant.Content != "new answer" {
				t.Fatal("new turn was not saved")
			}
			if err := conv.ImportJSON(saved); err != nil {
				t.Fatal(err)
			}
		})
	}
}
