package llmkit

import (
	"encoding/json"
	"fmt"
)

// MigrateConversationJSON converts legacy message histories into complete turns.
// Raw messages preserve image parts, tool payloads and provider-specific fields.
// Current snapshots are returned unchanged, making migration safe to repeat.
func MigrateConversationJSON(data string) (string, bool, error) {
	var state map[string]json.RawMessage
	if err := json.Unmarshal([]byte(data), &state); err != nil {
		return "", false, err
	}
	if _, ok := state["turns"]; ok {
		return data, false, nil
	}
	historyJSON, legacy := state["history"]
	if !legacy {
		return data, false, nil
	}
	var history []json.RawMessage
	if err := json.Unmarshal(historyJSON, &history); err != nil {
		return "", false, fmt.Errorf("invalid legacy history: %w", err)
	}
	turns := make([]map[string]json.RawMessage, 0)
	boundaries := map[int]int{0: 0}
	var turn map[string]json.RawMessage
	var tools []json.RawMessage
	for i, raw := range history {
		var message struct {
			Role      string            `json:"role"`
			ToolCalls []json.RawMessage `json:"tool_calls"`
		}
		if err := json.Unmarshal(raw, &message); err != nil {
			return "", false, fmt.Errorf("invalid legacy message %d: %w", i, err)
		}
		switch {
		case i == 0 && len(history) > 1 && message.Role == "assistant" && len(message.ToolCalls) == 0:
			// Legacy message-count trimming could remove only the first question.
			// Keep original indices for summaries and require complete turns afterward.
			boundaries[i+1] = 0
		case message.Role == "user" && turn == nil:
			turn = map[string]json.RawMessage{"user": raw}
			tools = nil
		case message.Role == "assistant" && turn != nil && len(message.ToolCalls) == 0:
			turn["assistant"] = raw
			if len(tools) > 0 {
				turn["tool_messages"], _ = json.Marshal(tools)
			}
			turns = append(turns, turn)
			boundaries[i+1] = len(turns)
			turn = nil
		case turn != nil && (message.Role == "tool" || message.Role == "assistant"):
			tools = append(tools, raw)
		default:
			return "", false, fmt.Errorf("unsupported legacy message sequence at message %d", i)
		}
	}
	if turn != nil {
		return "", false, fmt.Errorf("legacy history contains an incomplete turn")
	}
	convertBoundary := func(raw json.RawMessage) (json.RawMessage, error) {
		var index int
		if err := json.Unmarshal(raw, &index); err != nil {
			return nil, err
		}
		count, ok := boundaries[index]
		if !ok {
			return nil, fmt.Errorf("legacy summary boundary %d is not a complete turn", index)
		}
		return json.Marshal(count)
	}
	if raw, ok := state["summary_covered_messages"]; ok {
		value, err := convertBoundary(raw)
		if err != nil {
			return "", false, err
		}
		state["summary_covered_turns"] = value
		delete(state, "summary_covered_messages")
	}
	if raw, ok := state["trace_history"]; ok {
		var snapshots []map[string]json.RawMessage
		if err := json.Unmarshal(raw, &snapshots); err != nil {
			return "", false, err
		}
		for _, snapshot := range snapshots {
			if index, ok := snapshot["message_index"]; ok {
				value, err := convertBoundary(index)
				if err != nil {
					return "", false, err
				}
				snapshot["turn_count"] = value
				delete(snapshot, "message_index")
			}
		}
		state["trace_history"], _ = json.Marshal(snapshots)
	}
	state["turns"], _ = json.Marshal(turns)
	delete(state, "history")
	result, err := json.Marshal(state)
	return string(result), true, err
}
