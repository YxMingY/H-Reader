package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"hreader/llmkit"
	"hreader/services/book"
	"hreader/services/database"

	openai "github.com/sashabaranov/go-openai"
)

func TestTreeStreamReplaysOnlySelectedAncestors(t *testing.T) {
	dir, _ := isolatedAPIConfig(t)
	path := filepath.Join(dir, "tree.pdf")
	if err := os.WriteFile(path, []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	requests := make(chan openai.ChatCompletionRequest, 12)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req openai.ChatCompletionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		requests <- req
		if strings.Contains(req.Messages[len(req.Messages)-1].Content, "FAIL") {
			http.Error(w, "synthetic failure", 400)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: "+`{"choices":[{"index":0,"delta":{"role":"assistant","content":"answer"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer api.Close()
	client, err := llmkit.NewClient(llmkit.Config{Provider: llmkit.ProviderOpenAI, APIKey: "test", Model: "test", BaseURL: api.URL})
	if err != nil {
		t.Fatal(err)
	}
	svc := &ChatService{sidebar: apiRoute{client: client}}
	session, err := svc.CreateSession("book", path, "tree")
	if err != nil {
		t.Fatal(err)
	}
	id := session.SessionID
	var tools []openai.Tool
	send := func(q PDFQuestion) (ChatMessageRecord, []openai.ChatCompletionMessage) {
		t.Helper()
		q.Tools = true
		q.SessionID, q.BookPath, q.DocumentID, q.PageCount = id, path, "doc", 100
		var answer ChatMessageRecord
		var failed bool
		svc.runSessionQuestion(context.Background(), "book", path, q, true, func(name string, data any) {
			switch name {
			case "chat_done":
				answer = data.(streamAnswer).ChatMessageRecord
			case "chat_stream_error":
				failed = true
				if q.Message != "FAIL" {
					t.Fatalf("stream %s: %v", q.Message, data)
				}
			}
		})
		if failed != (q.Message == "FAIL") || !failed && (answer.NodeID == "" || answer.Content != "answer" || answer.ModelTurn != nil) {
			t.Fatalf("terminal event: %+v", answer)
		}
		select {
		case req := <-requests:
			if q.Message == "main only" {
				tools = req.Tools
			} else if q.Message == "aside" && (len(tools) == 0 || !reflect.DeepEqual(tools, req.Tools)) {
				t.Fatal("inline request changed PDF tool definitions or order")
			}
			return answer, req.Messages
		default:
			t.Fatal("no model request")
			return answer, nil
		}
	}
	a, _ := send(PDFQuestion{Message: "common", ReadingPage: 7, Initial: []PDFSource{{PDFRegion: PDFRegion{Page: 7}, Text: "common evidence"}}})
	b, main := send(PDFQuestion{Message: "main only", ReadingPage: 8})
	var question PDFQuestion
	if err := json.Unmarshal([]byte(`{"message":"aside","kind":"inline","quote":"sw","readingPage":10,"quoteAnchor":{"start":2,"end":4,"prefix":"an","suffix":"er"}}`), &question); err != nil {
		t.Fatal(err)
	}
	question.ParentID = a.NodeID
	wantAnchor := &QuoteAnchor{Start: 2, End: 4, Prefix: "an", Suffix: "er"}
	f, inline := send(question)
	question.QuoteAnchor = nil
	if f.QuoteAnchor != nil || inline[len(inline)-1].Content != sidebarText(question, true) {
		t.Fatal("quote anchor leaked into the answer or model prompt")
	}
	if len(main) < 4 || len(main) != len(inline) || !reflect.DeepEqual(main[:len(main)-1], inline[:len(inline)-1]) {
		t.Fatal("system prompt, evidence or common prefix changed")
	}
	draft := inline[len(inline)-1].Content
	if !strings.Contains(draft, "sw") || !strings.Contains(draft, "第 10 页") || strings.Contains(inline[0].Content, "第 10 页") {
		t.Fatal("missing or misplaced live reading context")
	}
	if f.Kind != "inline" || f.ParentID != a.NodeID || b.ParentID != a.NodeID {
		t.Fatal("incorrect fork metadata")
	}
	g, follow := send(PDFQuestion{Message: "follow", Kind: "inline", ParentID: f.NodeID})
	encoded, _ := json.Marshal(follow)
	if !strings.Contains(string(encoded), "aside") || strings.Contains(string(encoded), "main only") {
		t.Fatal("inline context leak")
	}
	// Simulate restarting and switching back without touching the cache selection.
	svc = &ChatService{sidebar: apiRoute{client: client}}
	detail, err := svc.LoadSession("book", path, id)
	if err != nil || len(detail.Messages) != 4 || len(detail.TreeMessages) != 8 || detail.Messages[3].NodeID != b.NodeID || detail.LLMState != "" {
		t.Fatalf("default path mismatch: %v", err)
	}
	for _, m := range detail.TreeMessages {
		if len(m.ModelTurn) > 0 || m.Deleted {
			t.Fatal("exposed internal state")
		}
	}
	detail, err = svc.LoadSessionPath("book", path, id, g.NodeID)
	if err != nil || len(detail.Messages) != 6 || detail.LLMState == "" || detail.Messages[2].Content != "aside" {
		t.Fatalf("inline reload: %v", err)
	}
	for i, msg := range detail.Messages {
		var want *QuoteAnchor
		if i == 2 {
			want = wantAnchor
		}
		if !reflect.DeepEqual(msg.QuoteAnchor, want) {
			t.Fatalf("message %d: unexpected quote anchor %+v", i, msg.QuoteAnchor)
		}
	}
	for _, nonLeaf := range []string{f.NodeID, b.NodeID} {
		if err := svc.DeleteInlineRound("book", path, id, nonLeaf); err == nil {
			t.Fatal("deleted a parent or ordinary turn")
		}
	}
	send(PDFQuestion{Message: "FAIL", ReplaceID: g.NodeID, Kind: "inline", ParentID: f.NodeID})
	if _, err = svc.LoadSessionPath("book", path, id, g.NodeID); err != nil {
		t.Fatal("failed inline edit erased old leaf", err)
	}
	edited, _ := send(PDFQuestion{Message: "edited", ReplaceID: g.NodeID, Kind: "inline", ParentID: f.NodeID})
	if err = svc.DeleteInlineRound("book", path, id, edited.NodeID); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.LoadSessionPath("book", path, id, edited.NodeID); err == nil {
		t.Fatal("deleted inline leaf still accessible")
	}
	send(PDFQuestion{Message: "FAIL", ReplaceID: b.NodeID})
	if _, err = svc.LoadSessionPath("book", path, id, b.NodeID); err != nil {
		t.Fatal("failed edit erased old leaf", err)
	}
	c, back := send(PDFQuestion{Message: "main follow"})
	encoded, _ = json.Marshal(back)
	if c.ParentID != b.NodeID || strings.Contains(string(encoded), "aside") || !strings.Contains(string(encoded), "main only") || !strings.Contains(string(encoded), "common evidence") {
		t.Fatal("main replay lost evidence or used inline state")
	}
	if err = svc.DeleteTreeBranch("book", path, id, f.NodeID); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.LoadSessionPath("book", path, id, g.NodeID); err == nil {
		t.Fatal("deleted descendant accessible")
	}
	detail, err = svc.LoadSession("book", path, id)
	if err != nil || len(detail.TreeMessages) != 6 || detail.Summary.MessageCount != 6 || detail.LLMState == "" {
		t.Fatal("subtree deletion changed another path", err)
	}
	scope, _ := svc.resolveScope("book", path)
	stored, err := svc.loadStoredSession(scope, id)
	if err != nil || len(stored.Messages) != 12 || stored.StateTip != c.NodeID {
		t.Fatal("tombstones/cache not persisted", err)
	}
	for i, m := range stored.Messages {
		if m.Deleted != (i >= 4 && i < 10) {
			t.Errorf("unexpected tombstone %d", i)
		}
	}
}

func TestTreeProjectionAndValidation(t *testing.T) {
	node := func(id, p string) ChatMessageRecord {
		return ChatMessageRecord{NodeID: id, ParentID: p, Role: "user", Content: id}
	}
	for _, rows := range [][]ChatMessageRecord{
		{node("a", "b"), node("b", "a")}, {node("a", "other")}, {node("a", ""), node("a", "")},
	} {
		if _, err := indexTree(rows); err == nil {
			t.Fatal("invalid tree accepted")
		}
	}
	rows := []ChatMessageRecord{node("c", "b"), node("a", ""), node("b", "a")}
	rows[2].Deleted = true
	tree, err := indexTree(rows)
	if err != nil {
		t.Fatal(err)
	}
	path, err := tree.path(tree.mainTip())
	if err != nil || len(path) != 2 || path[1].ParentID != "a" || rows[0].ParentID != "b" {
		t.Fatal("concurrent reply lost or original edges mutated")
	}
	if _, _, err = tree.requestPath(PDFQuestion{ReplaceID: "a"}); err == nil {
		t.Fatal("replaced ancestor")
	}
	if _, _, err = tree.requestPath(PDFQuestion{ParentID: "b"}); err == nil {
		t.Fatal("resurrected tombstone")
	}
	if tip, path, err := tree.requestPath(PDFQuestion{ParentID: rootTip}); err != nil || tip != "" || len(path) != 0 {
		t.Fatal("explicit root did not start a new path")
	}
}

func TestTreeEditMovesOnlyLeafPins(t *testing.T) {
	svc, scope, s, pins := annotationSession(t)
	id := s.SessionID
	s.Messages = append(s.Messages, ChatMessageRecord{NodeID: "other", ParentID: "node0", Role: "user", Content: "other question"}, ChatMessageRecord{NodeID: "other", ParentID: "node0", Role: "assistant", Content: "other answer"})
	if err := svc.persistSession(scope, s); err != nil {
		t.Fatal(err)
	}
	other := book.Annotation{ID: "fork", SessionID: id, NodeID: "other", MessageIndex: 2, PageNum: 4, Note: "other question"}
	if err := (&book.AnnotationService{}).AddAnnotation(scope.BookPath, other); err != nil {
		t.Fatal(err)
	}
	q := PDFQuestion{ReplaceID: "node1", Message: "new"}
	if _, err := s.requestState(&q); err != nil {
		t.Fatal(err)
	}
	if err := s.completeTurn(scope, q, ChatMessageRecord{Content: "reply"}, `{"turns":[{"user":{"role":"user","content":"new"},"assistant":{"role":"assistant","content":"reply"}}]}`, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := svc.persistSession(scope, s); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		pins[i].NodeID = s.StateTip
		pins[i].Note = "reply"
	}
	pins[1].Note = "new"
	assertPins(t, scope.BookPath, append(pins, other))
	if err := svc.DeleteTreeBranch("book", scope.BookPath, id, s.StateTip); err != nil {
		t.Fatal(err)
	}
	assertPins(t, scope.BookPath, []book.Annotation{pins[0], pins[4], other})
}

func TestTreeDirectLoadMigratesLegacyBeforeSaving(t *testing.T) {
	isolatedAPIConfig(t)
	session := database.Session{ID: "legacy"}
	if err := session.Save(json.RawMessage(`{"session_id":"legacy","messages":[{"role":"user","content":"q","extra":"legacy"},{"role":"assistant","content":"a"}]}`)); err != nil {
		t.Fatal(err)
	}
	svc := &ChatService{}
	d, err := svc.LoadSession("library", "", session.ID)
	if err != nil || len(d.Messages) != 2 || d.Messages[0].NodeID == "" || d.Messages[0].NodeID != d.Messages[1].NodeID {
		t.Fatal("legacy load", err)
	}
	if err = svc.UpdateSessionTitle("library", "", session.ID, "renamed"); err != nil {
		t.Fatal(err)
	}
	var raw json.RawMessage
	if err = session.Load(&raw); err != nil || !strings.Contains(string(raw), `"extra":"legacy"`) {
		t.Fatal("mutated migrated node", err)
	}
}

func TestTreeSummaryNeverFollowsNavigation(t *testing.T) {
	s := &storedChatSession{StateTip: "b", LLMStateJSON: `{"trace":"private summary","summary_covered_turns":1,"turns":[]}`}
	for _, n := range []struct{ id, parent string }{{"a", ""}, {"b", "a"}, {"f", "a"}} {
		for _, role := range []string{"user", "assistant"} {
			s.Messages = append(s.Messages, ChatMessageRecord{NodeID: n.id, ParentID: n.parent, Role: role, Content: n.id + "-" + role})
		}
	}
	for _, tip := range []string{"a", "f", rootTip} {
		state, err := s.requestState(&PDFQuestion{ParentID: tip})
		if err != nil || strings.Contains(state, "private summary") || strings.Contains(state, "b-user") {
			t.Fatalf("private state leaked to %s: %s, %v", tip, state, err)
		}
		if tip == "f" && (!strings.Contains(state, "a-user") || !strings.Contains(state, "f-user")) {
			t.Fatal("missing ancestor on branch")
		}
	}
	state, err := s.requestState(&PDFQuestion{})
	if err != nil || state != s.LLMStateJSON {
		t.Fatal("lost matching main line state", err)
	}
}

func TestTreeCompactionAcrossReloadAndBranchSwitch(t *testing.T) {
	isolatedAPIConfig(t)
	// Record both internal summarization and final model calls. The mock can
	// only produce a private summary after seeing that branch's source text.
	calls := make(chan openai.ChatCompletionRequest, 64)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req openai.ChatCompletionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		calls <- req
		if req.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: "+`{"choices":[{"index":0,"delta":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
			return
		}
		notes := "shared"
		for _, msg := range req.Messages {
			for _, label := range []string{"MAIN", "ASIDE"} {
				if strings.Contains(msg.Content, label) {
					notes = label + "-summary"
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":%q}}]}`, notes)
	}))
	defer server.Close()
	client, err := llmkit.NewClient(llmkit.Config{Provider: llmkit.ProviderOpenAI, APIKey: "test", Model: "test", BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	restart := func() *ChatService { return &ChatService{sidebar: apiRoute{client: client}} }
	svc := restart()
	session, err := svc.CreateSession("library", "", "compaction test")
	if err != nil {
		t.Fatal(err)
	}
	id := session.SessionID
	budget := func(limit int) {
		t.Helper()
		if _, err := svc.SetSessionContextBudget("library", "", id, limit); err != nil {
			t.Fatal(err)
		}
	}
	send := func(q PDFQuestion, forbidden, wantSummary string, requireCompression bool) string {
		t.Helper()
		q.SessionID = id
		var tip string
		svc.runSessionQuestion(context.Background(), "library", "", q, false, func(name string, data any) {
			if name == "chat_stream_error" {
				t.Fatalf("send failed: %v", data)
			}
			if name == "chat_done" {
				tip = data.(streamAnswer).NodeID
			}
		})
		var compressed, answered bool
		for len(calls) > 0 {
			req := <-calls
			for _, m := range req.Messages {
				if forbidden != "" && strings.Contains(m.Content, forbidden) {
					t.Fatalf("other branch %s leaked into stream=%v", forbidden, req.Stream)
				}
			}
			if !req.Stream {
				compressed = true
				continue
			}
			answered = true
			if wantSummary != "" && !strings.Contains(req.Messages[0].Content, wantSummary) {
				t.Fatalf("missing %s in model request", wantSummary)
			}
		}
		if strings.HasPrefix(q.Message, "back to ") && compressed {
			t.Fatal("cached branch required redundant compression", q.Message)
		}
		if tip == "" || !answered || requireCompression && !compressed {
			t.Fatalf("incomplete turn: tip=%s answered=%v compressed=%v", tip, answered, compressed)
		}
		return tip
	}
	root := send(PDFQuestion{Message: "shared root"}, "", "", false)
	compress := func(label, other, kind string) string {
		t.Helper()
		budget(65536)
		tip := send(PDFQuestion{ParentID: root, Kind: kind, Message: label + "-source " + strings.Repeat("z", 24000)}, other, "", false)
		for i := 0; i < sidebarProtectedRounds; i++ {
			tip = send(PDFQuestion{ParentID: tip, Kind: kind, Message: "short turn"}, other, "", false)
		}
		budget(minimumSidebarBudget)
		tip = send(PDFQuestion{ParentID: tip, Kind: kind, Message: "compact"}, other, label+"-summary", true)
		svc = restart()
		d, err := svc.LoadSessionPath("library", "", id, tip)
		if err != nil {
			t.Fatal(err)
		}
		var saved struct {
			Trace   string `json:"trace"`
			Covered int    `json:"summary_covered_turns"`
		}
		if json.Unmarshal([]byte(d.LLMState), &saved) != nil || saved.Covered < 2 || saved.Trace != label+"-summary" || strings.Contains(d.LLMState, other) {
			t.Fatalf("wrong persisted summary: %+v", saved)
		}
		return send(PDFQuestion{ParentID: tip, Kind: kind, Message: "resume"}, other, label+"-summary", false)
	}
	main := compress("MAIN", "ASIDE", "")
	aside := compress("ASIDE", "MAIN", "inline")
	svc = restart()
	send(PDFQuestion{ParentID: main, Message: "back to main"}, "ASIDE", "MAIN-summary", false)
	send(PDFQuestion{ParentID: aside, Kind: "inline", Message: "back to aside"}, "MAIN", "ASIDE-summary", false)
}

func TestTreeLegacyEvidenceOnEarlierBranch(t *testing.T) {
	isolatedAPIConfig(t)
	session := database.Session{ID: "legacy-evidence"}
	state := `{"turns":[{"user":{"role":"user","content":"Q"},"assistant":{"role":"assistant","content":"A"},"evidence":"preserved PDF evidence"},{"user":{"role":"user","content":"later"},"assistant":{"role":"assistant","content":"private"},"evidence":"unrelated"}]}`
	if err := session.Save(map[string]any{"session_id": session.ID, "llm_state_json": state,
		"messages": []map[string]string{{"role": "user", "content": "Q"}, {"role": "assistant", "content": "A"}, {"role": "user", "content": "later"}, {"role": "assistant", "content": "private"}}}); err != nil {
		t.Fatal(err)
	}
	svc := &ChatService{}
	scope, err := svc.resolveScope("library", "")
	if err != nil {
		t.Fatal(err)
	}
	stored, err := svc.loadStoredSession(scope, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	reconstructed, err := stored.requestState(&PDFQuestion{ParentID: stored.Messages[0].NodeID})
	if err != nil || !strings.Contains(reconstructed, "preserved PDF evidence") || strings.Contains(reconstructed, "unrelated") || strings.Contains(reconstructed, "private") {
		t.Fatal("incorrect evidence scope", reconstructed, err)
	}
}
