package chat

import (
	"fmt"
	"time"

	"hreader/services/book"
)

// DeleteTreeBranch tombstones the selected subtree, never a positional suffix.
func (c *ChatService) DeleteTreeBranch(scopeType, bookPath, sessionID, nodeID string) error {
	if nodeID == "" {
		return fmt.Errorf("missing branch node")
	}
	_, err := c.deleteRounds(scopeType, bookPath, sessionID, nodeID, 0, false, false)
	return err
}

// DeleteInlineRound checks the live tree under the same lock as the deletion.
func (c *ChatService) DeleteInlineRound(scopeType, bookPath, sessionID, nodeID string) error {
	if nodeID == "" {
		return fmt.Errorf("missing inline node")
	}
	_, err := c.deleteRounds(scopeType, bookPath, sessionID, nodeID, 0, false, true)
	return err
}

// RollbackSessionMessages is retained for older callers. Stop at a fork:
// removing a shared ancestor would also remove an unrelated conversation.
func (c *ChatService) RollbackSessionMessages(scopeType, bookPath, sessionID string, n int) (int, error) {
	return c.deleteRounds(scopeType, bookPath, sessionID, "", n, false, false)
}

// PrepareSessionMessageEdit is the legacy two-step API. New clients pass
// replaceId on the send itself, so cancellation leaves even the old leaf intact.
func (c *ChatService) PrepareSessionMessageEdit(scopeType, bookPath, sessionID string) (int, error) {
	return c.deleteRounds(scopeType, bookPath, sessionID, "", 1, true, false)
}

func (c *ChatService) deleteRounds(scopeType, bookPath, sessionID, id string, n int, edit, inlineLeafOnly bool) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	scope, err := c.resolveScope(scopeType, bookPath)
	if err != nil {
		return 0, err
	}
	release, err := scope.session(sessionID).BeginActivity()
	if err != nil {
		return 0, err
	}
	defer release()
	stored, err := c.loadStoredSession(scope, sessionID)
	if err != nil {
		return 0, err
	}
	t, err := indexTree(stored.Messages)
	if err != nil {
		return 0, err
	}
	if id == "" {
		tip := t.mainTip()
		for n > 0 && tip != "" {
			children := t.nodes[tip].children
			if len(children) > 1 || len(children) == 1 && children[0] != id {
				break
			}
			id = tip
			tip = t.nodes[id].parent
			n--
		}
		if id == "" {
			return 0, nil
		}
	}
	if t.nodes[id] == nil {
		return 0, fmt.Errorf("unknown chat node %q", id)
	}
	if inlineLeafOnly && (!t.live(id) || t.nodes[id].kind != "inline" || len(t.nodes[id].children) != 0) {
		return 0, fmt.Errorf("只能删除没有后续对话的原地问末轮")
	}
	if !t.live(id) {
		return 0, nil
	}
	count, err := stored.tombstone(scope, t, id, edit)
	if err != nil {
		return 0, err
	}
	stored.UpdatedAt = time.Now().Format(time.RFC3339)
	if err := c.persistSession(scope, stored); err != nil {
		return 0, err
	}
	return count, nil
}

func (s *storedChatSession) tombstone(scope *chatScopeMeta, t *sessionTree, id string, edit bool) (int, error) {
	queue := []string{id}
	removed := map[string]bool{}
	for i := 0; i < len(queue); i++ {
		removed[queue[i]] = true
		queue = append(queue, t.nodes[queue[i]].children...)
	}
	if scope.BookHash != "" {
		if err := s.removePins(scope, t, id, removed, edit); err != nil {
			return 0, err
		}
	}
	for i := range s.Messages {
		if removed[s.Messages[i].NodeID] {
			s.Messages[i].Deleted = true
			s.MessageCount--
		}
	}
	if removed[s.StateTip] {
		s.StateTip, s.LLMStateJSON = "", ""
	}
	return len(queue), nil
}

func (s *storedChatSession) removePins(scope *chatScopeMeta, t *sessionTree, id string, removed map[string]bool, edit bool) error {
	parent := t.nodes[id].parent
	path, err := t.path(parent)
	if err != nil {
		return err
	}
	first := len(path)
	pins, err := book.AnnotationsForSession(scope.BookHash, s.SessionID, first)
	if err != nil {
		return err
	}
	main, err := t.path(t.mainTip())
	if err != nil {
		return err
	}
	s.EditedMessagePins = nil
	var keep, transfer []book.Annotation
	for _, pin := range pins {
		node := pin.NodeID
		if node == "" && pin.MessageIndex < len(main) {
			node = main[pin.MessageIndex].NodeID
		}
		if !removed[node] {
			keep = append(keep, pin)
			continue
		}
		if edit && node == id && pin.MessageIndex < first+2 {
			transfer = append(transfer, pin)
		}
	}
	if len(transfer) > 0 {
		s.EditedMessagePins = &editedMessagePins{ParentID: parent, MessageIndex: first, Pins: transfer}
	}
	if len(keep) != len(pins) {
		s.PendingAnnotationSync = &annotationSync{RemoveFrom: &first, Upserts: keep}
	}
	return nil
}

func (s *storedChatSession) completeTurn(scope *chatScopeMeta, q PDFQuestion, answer ChatMessageRecord, state string, now time.Time) error {
	if q.ReplaceID != "" {
		t, err := indexTree(s.Messages)
		if err != nil {
			return err
		}
		if !t.live(q.ReplaceID) || len(t.nodes[q.ReplaceID].children) > 0 || t.nodes[q.ReplaceID].parent != q.ParentID {
			return fmt.Errorf("edited leaf changed")
		}
		if _, err := s.tombstone(scope, t, q.ReplaceID, true); err != nil {
			return err
		}
	}
	if err := s.appendTurn(q, answer, state, now); err != nil {
		return err
	}
	if pending := s.EditedMessagePins; pending != nil && pending.ParentID == q.ParentID {
		if s.PendingAnnotationSync == nil {
			s.PendingAnnotationSync = &annotationSync{}
		}
		for _, pin := range pending.Pins {
			offset := pin.MessageIndex - pending.MessageIndex
			if offset < 0 || offset > 1 {
				continue
			}
			msg := s.Messages[len(s.Messages)-2+offset]
			pin.NodeID = msg.NodeID
			pin.Note = msg.Content
			s.PendingAnnotationSync.Upserts = append(s.PendingAnnotationSync.Upserts, pin)
		}
		s.EditedMessagePins = nil
	}
	return nil
}
