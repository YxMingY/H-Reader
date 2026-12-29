package chat

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"hreader/services/book"
)

type RemoteBridge struct {
	Sources func(context.Context) ([]LibrarySource, int)
	Allowed func(context.Context, string, string) bool
	Call    func(context.Context, string, RemoteRequest, any) error
	Catalog func(ctx context.Context, peer, library, folder string) (*book.Catalog, error)
}
type RemoteRequest struct {
	Library, Action, Session, Title string
	Round                           []ChatMessageRecord
}

func (c *ChatService) catalog(ctx context.Context, key, folder string) (*book.Catalog, error) {
	if peer, id, ok := strings.Cut(key, "/"); ok {
		if c.Remote == nil || c.Remote.Catalog == nil {
			return nil, errors.New("远程书库不可用")
		}
		return c.Remote.Catalog(ctx, peer, id, folder)
	}
	return book.Snapshot(c.Books, key, folder)
}
func (c *ChatService) remoteCall(scope *chatScopeMeta, action, id, title string, round []ChatMessageRecord, out any) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for i := range round {
		round[i].ModelTurn = nil
	}
	return c.Remote.Call(ctx, scope.Peer, RemoteRequest{scope.LibraryID, action, id, title, round}, out)
}

// ServeRemote only accepts a locally authorized library. Never forward peer requests.
func ServeRemote(ctx context.Context, c *ChatService, r RemoteRequest, allowed func() bool) (any, error) {
	if r.Library == "" || strings.Contains(r.Library, "/") {
		return nil, errors.New("无效书库")
	}
	// A queued write must never outlive its connection or authorization.
	if !c.mu.TryLock() {
		ticker := time.NewTicker(40 * time.Millisecond)
		defer ticker.Stop()
		for !c.mu.TryLock() {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-ticker.C:
			}
		}
	}
	defer c.mu.Unlock()
	if ctx.Err() != nil || !allowed() {
		return nil, errors.New("会话授权已失效")
	}
	switch r.Action {
	case "list":
		return c.lockedListSessions(chatScopeLibrary, r.Library)
	case "create":
		return c.lockedCreateSession(chatScopeLibrary, r.Library, r.Title)
	case "load":
		d, err := c.lockedLoadSessionPath(chatScopeLibrary, r.Library, r.Session, "")
		if err != nil {
			return nil, err
		}
		d.LLMState = ""
		d.Messages = nil
		for i := range d.TreeMessages {
			m := &d.TreeMessages[i]
			m.ModelTurn = nil
			m.Attachments = sharedImages(m.Attachments)
		}
		return d, nil
	case "rename":
		return true, c.lockedUpdateSessionTitle(chatScopeLibrary, r.Library, r.Session, r.Title)
	case "append":

		scope := &chatScopeMeta{ScopeType: chatScopeLibrary, LibraryID: r.Library}
		release, err := scope.session(r.Session).BeginActivity()
		if err != nil {
			return nil, err
		}
		defer release()
		s, err := c.loadStoredSession(scope, r.Session)
		if err != nil {
			return nil, err
		}
		return true, c.appendRemote(scope, s, r.Round)
	}
	return nil, errors.New("不支持的会话操作")
}
func sharedImages(images []string) []string {
	var out []string
	for _, img := range images {
		if strings.HasPrefix(img, "data:image/") {
			out = append(out, img)
		}
	}
	return out
}
func (c *ChatService) appendRemote(scope *chatScopeMeta, s *storedChatSession, round []ChatMessageRecord) error {
	invalid := errors.New("无效的远程问答或父节点已删除")
	if len(round) != 2 {
		return invalid
	}
	u, a := &round[0], &round[1]
	if uuid.Validate(u.NodeID) != nil || u.NodeID != a.NodeID || u.ParentID != a.ParentID || u.Role != "user" || a.Role != "assistant" || u.Kind != a.Kind || (u.Kind != "" && u.Kind != "inline") || u.Deleted || a.Deleted || strings.TrimSpace(u.Content) == "" || strings.TrimSpace(a.Content) == "" {
		return invalid
	}
	tree, err := indexTree(s.Messages)
	if err != nil || tree.nodes[u.NodeID] != nil || u.ParentID != "" && !tree.live(u.ParentID) {
		return invalid
	}
	now := time.Now()
	for i := range round {
		m := &round[i]
		m.ModelTurn = nil
		m.CreatedAt = now.Format(time.RFC3339Nano)
		m.Attachments = sharedImages(m.Attachments)
		for j := range m.PDFSources {
			m.PDFSources[j].ShelfID = scope.LibraryID
		}
	}
	if len(s.Messages) == 0 && !s.TitleManuallySet {
		s.Title = extractTitleFromFirstMessage(u.Content)
	}
	s.Messages = append(s.Messages, round...)
	s.StateTip, s.LLMStateJSON = "", ""
	s.UpdatedAt = now.Format(time.RFC3339)
	return c.persistSession(scope, s)
}
