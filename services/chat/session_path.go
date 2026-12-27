package chat

import (
	"encoding/json"
	"fmt"
	"strings"

	"hreader/llmkit"

	openai "github.com/sashabaranov/go-openai"
)

// Keep just the new summary at a compression boundary. Depth guards against
// reusing it after sync projects a reply past a deleted ancestor. Parent
// links are immutable; a projected path can only lose ancestors.
type pathCheckpoint struct {
	Depth   int    `json:"depth"`
	Covered int    `json:"summary_covered_turns"`
	Trace   string `json:"trace"`
}

func checkpointOf(turn json.RawMessage) pathCheckpoint {
	var data struct {
		Checkpoint pathCheckpoint `json:"pathCheckpoint"`
	}
	if len(turn) > 0 {
		_ = json.Unmarshal(turn, &data)
	}
	return data.Checkpoint
}

// Keep the exact llmkit turn when it contains more than the two display
// strings. Never copy a system prompt, another turn or a summary into a node.
func (s *storedChatSession) attachModelTurn(answer *ChatMessageRecord, state string, user ChatMessageRecord) error {
	var snapshot struct {
		Turns   []json.RawMessage `json:"turns"`
		Covered int               `json:"summary_covered_turns"`
		Trace   string            `json:"trace"`
	}
	if err := json.Unmarshal([]byte(state), &snapshot); err != nil {
		return err
	}
	if len(snapshot.Turns) == 0 {
		return fmt.Errorf("missing completed model turn")
	}
	raw := snapshot.Turns[len(snapshot.Turns)-1]
	if snapshot.Trace != "" && snapshot.Covered > 0 && snapshot.Covered <= len(snapshot.Turns) {
		// Look backwards along this path, not at the most recent sibling.
		parent, depth := user.ParentID, len(snapshot.Turns)-1
		var previous pathCheckpoint
		for i := len(s.Messages) - 1; i >= 0 && parent != ""; i-- {
			m := s.Messages[i]
			if m.NodeID != parent || m.Role != "assistant" || m.Deleted {
				continue
			}
			if cp := checkpointOf(m.ModelTurn); cp.Depth == depth && cp.Trace != "" {
				previous = cp
				break
			}
			parent = m.ParentID
			depth--
		}
		if previous.Trace != snapshot.Trace || previous.Covered != snapshot.Covered {
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(raw, &fields); err != nil {
				return err
			}
			fields["pathCheckpoint"], _ = json.Marshal(pathCheckpoint{len(snapshot.Turns), snapshot.Covered, snapshot.Trace})
			answer.ModelTurn, _ = json.Marshal(fields)
			return nil
		}
	}
	var turn struct {
		User, Assistant openai.ChatCompletionMessage
		Evidence        string
		Tools           []json.RawMessage `json:"tool_messages"`
	}
	if err := json.Unmarshal(raw, &turn); err != nil {
		return err
	}
	if turn.Evidence != "" || len(turn.Tools) > 0 || turn.Assistant.ReasoningContent != "" ||
		turn.User.Content != sidebarText(PDFQuestion{Message: user.Content, Kind: user.Kind, Quote: user.Quote, ReadingPage: user.ReadingPage}, false) ||
		turn.Assistant.Content != answer.Content {
		answer.ModelTurn = raw
	}
	return nil
}

// A cached summary is scoped to its exact tip. Other paths can use
// checkpoints from their own immutable ancestor chain, never from siblings.
func (s *storedChatSession) pathState(tip string, path []ChatMessageRecord) (string, error) {
	if tip == "" {
		return "", nil
	}
	if tip == s.StateTip && s.LLMStateJSON != "" {
		return s.LLMStateJSON, nil
	}
	turns := make([]json.RawMessage, 0, len(path)/2)
	var checkpoint pathCheckpoint
	for i := 1; i < len(path); i++ {
		u, a := path[i-1], path[i]
		if u.NodeID != a.NodeID || u.Role != "user" || a.Role != "assistant" {
			continue
		}
		if len(a.ModelTurn) > 0 {
			turns = append(turns, a.ModelTurn)
			if cp := checkpointOf(a.ModelTurn); cp.Depth == len(turns) && cp.Covered > 0 && cp.Covered <= len(turns) && cp.Trace != "" {
				checkpoint = cp
			}
			continue
		}
		// Legacy/ordinary nodes. Never reopen a local path from a synced record.
		builder := llmkit.NewMessageBuilder()
		for _, image := range u.Attachments {
			switch {
			case strings.HasPrefix(image, "https://"), strings.HasPrefix(image, "http://"):
				builder.AddImageURL(image)
			case strings.HasPrefix(image, "data:image/"):
				builder.AddImageBase64(image)
			}
		}
		q := PDFQuestion{Message: u.Content, Kind: u.Kind, Quote: u.Quote, ReadingPage: u.ReadingPage, Anchor: u.PDFAnchor, Anchors: u.PDFAnchors}
		if anchors := q.selectionAnchors(); len(anchors) > 0 {
			q.DocumentID = anchors[0].DocumentID
		}
		msg := builder.AddText(sidebarText(q, q.DocumentID != "")).Build()
		raw, err := json.Marshal(map[string]openai.ChatCompletionMessage{
			"user": msg, "assistant": {Role: "assistant", Content: a.Content},
		})
		if err != nil {
			return "", err
		}
		turns = append(turns, raw)
	}
	snapshot := map[string]any{"turns": turns}
	if checkpoint.Trace != "" {
		snapshot["trace"] = checkpoint.Trace
		snapshot["summary_covered_turns"] = checkpoint.Covered
	}
	data, err := json.Marshal(snapshot)
	return string(data), err
}

func (s *storedChatSession) requestState(q *PDFQuestion) (string, error) {
	tree, err := indexTree(s.Messages)
	if err != nil {
		return "", err
	}
	tip, path, err := tree.requestPath(*q)
	if err != nil {
		return "", err
	}
	q.ParentID = tip
	return s.pathState(tip, path)
}

func (s *storedChatSession) detail(c *ChatService, tip string) (ChatSessionDetail, error) {
	tree, err := indexTree(s.Messages)
	if err != nil {
		return ChatSessionDetail{}, err
	}
	if tip == "" {
		tip = tree.mainTip()
	} else if tip == rootTip {
		tip = ""
	}
	path, err := tree.path(tip)
	if err != nil {
		return ChatSessionDetail{}, err
	}
	view := *s
	view.Messages = path
	if tip == "" || tip != s.StateTip {
		view.LLMStateJSON = ""
	}
	restoreToolNarration(&view)
	visible := tree.visible()
	for i := range visible {
		visible[i].ModelTurn = nil
	}
	for i := range path {
		path[i].ModelTurn = nil
	}
	return ChatSessionDetail{
		Context: c.sessionContext(s), Summary: summaryFromStoredSession(s),
		Messages: path, TreeMessages: visible, LLMState: view.LLMStateJSON,
	}, nil
}
