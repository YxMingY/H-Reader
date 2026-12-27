package chat

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"hreader/llmkit"
	"hreader/services/book"
)

func annotationSession(t *testing.T) (*ChatService, *chatScopeMeta, *storedChatSession, []book.Annotation) {
	t.Helper()
	dir, _ := isolatedAPIConfig(t)
	path := filepath.Join(dir, "pins.pdf")
	if err := os.WriteFile(path, []byte("synthetic PDF"), 0600); err != nil {
		t.Fatal(err)
	}
	client, err := llmkit.NewClient(llmkit.Config{Provider: llmkit.ProviderOpenAI, APIKey: "test", Model: "test", BaseURL: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	service := &ChatService{sidebar: apiRoute{client: client}}
	summary, err := service.CreateSession("book", path, "Pins")
	if err != nil {
		t.Fatal(err)
	}
	scope, err := service.resolveScope("book", path)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := service.loadStoredSession(scope, summary.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	var turns []map[string]any
	for i := 0; i < 2; i++ {
		user, answer := fmt.Sprintf("question %d", i), fmt.Sprintf("answer %d", i)
		turns = append(turns, map[string]any{"user": map[string]string{"role": "user", "content": user}, "assistant": map[string]string{"role": "assistant", "content": answer}})
		id := fmt.Sprintf("node%d", i)
		stored.Messages = append(stored.Messages, ChatMessageRecord{NodeID: id, ParentID: stored.StateTip, Role: "user", Content: user}, ChatMessageRecord{NodeID: id, ParentID: stored.StateTip, Role: "assistant", Content: answer})
		stored.StateTip = id
	}
	state, _ := json.Marshal(map[string]any{"turns": turns})
	stored.LLMStateJSON = string(state)
	stored.MessageCount = len(stored.Messages)
	if err := service.persistSession(scope, stored); err != nil {
		t.Fatal(err)
	}
	pins := []book.Annotation{
		{ID: "earlier", SessionID: stored.SessionID, MessageIndex: 0, PageNum: 1, X: .1, Y: .2, Note: "question 0"},
		{ID: "user", SessionID: stored.SessionID, MessageIndex: 2, PageNum: 2, X: .2, Y: .3, Note: "question 1"},
		{ID: "assistant", SessionID: stored.SessionID, MessageIndex: 3, PageNum: 3, X: .3, Y: .4, Note: "answer 1"},
		{ID: "assistant-second", SessionID: stored.SessionID, MessageIndex: 3, PageNum: 4, X: .4, Y: .5, Note: "answer 1"},
		{ID: "other", SessionID: "another-session", MessageIndex: 3, PageNum: 5, X: .5, Y: .6, Note: "other"},
	}
	pins[1].SelectionRegions = []book.SelectionRegion{{Page: 2, Rects: [][4]float64{{10, 12, 50, 15}}}}
	annotations := &book.AnnotationService{}
	for _, pin := range pins {
		if err := annotations.AddAnnotation(path, pin); err != nil {
			t.Fatal(err)
		}
	}
	if err := annotations.SetAnnotationUnderlineHidden(path, pins[1].ID, true); err != nil {
		t.Fatal(err)
	}
	pins[1].UnderlineHidden = true
	return service, scope, stored, pins
}

func assertPins(t *testing.T, path string, expected []book.Annotation) {
	t.Helper()
	pins, err := (&book.AnnotationService{}).GetAnnotations(path)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]book.Annotation{}
	for _, pin := range pins {
		byID[pin.ID] = pin
	}
	want := map[string]book.Annotation{}
	for _, pin := range expected {
		want[pin.ID] = pin
	}
	if !reflect.DeepEqual(byID, want) {
		t.Fatalf("pins = %+v, want %+v", byID, want)
	}
}

func TestRollbackRemovesOnlyAffectedRoundPins(t *testing.T) {
	service, scope, stored, pins := annotationSession(t)
	count, err := service.RollbackSessionMessages("book", scope.BookPath, stored.SessionID, 1)
	if err != nil || count != 1 {
		t.Fatalf("rollback = %d, %v", count, err)
	}
	assertPins(t, scope.BookPath, []book.Annotation{pins[0], pins[4]})
	saved, err := service.loadStoredSession(scope, stored.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.Messages) != 4 || !saved.Messages[2].Deleted || !saved.Messages[3].Deleted || saved.MessageCount != 2 || saved.EditedMessagePins != nil {
		t.Fatalf("unexpected saved state: %+v", saved)
	}
	// A new answer at the same message index must not inherit deleted pins.
	saved.Messages = append(saved.Messages, ChatMessageRecord{NodeID: "new", ParentID: "node0", Role: "user", Content: "new"}, ChatMessageRecord{NodeID: "new", ParentID: "node0", Role: "assistant", Content: "new answer"})
	if err := service.persistSession(scope, saved); err != nil {
		t.Fatal(err)
	}
	assertPins(t, scope.BookPath, []book.Annotation{pins[0], pins[4]})
}

func TestEditRestoresPinsAfterRestartAndFailedSend(t *testing.T) {
	service, scope, stored, pins := annotationSession(t)
	count, err := service.PrepareSessionMessageEdit("book", scope.BookPath, stored.SessionID)
	if err != nil || count != 1 {
		t.Fatalf("edit = %d, %v", count, err)
	}
	assertPins(t, scope.BookPath, []book.Annotation{pins[0], pins[4]})
	// Use a fresh service to prove the edit is persisted, not held in UI memory.
	fail := true
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail {
			http.Error(w, "test failure", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"updated answer"}}]}`)
	}))
	defer api.Close()
	client, err := llmkit.NewClient(llmkit.Config{APIKey: "test", Model: "test", BaseURL: api.URL})
	if err != nil {
		t.Fatal(err)
	}
	restarted := &ChatService{sidebar: apiRoute{client: client}}
	if _, err := restarted.SendMessageInSession("book", scope.BookPath, stored.SessionID, "updated question", nil); err == nil {
		t.Fatal("expected failed send")
	}
	assertPins(t, scope.BookPath, []book.Annotation{pins[0], pins[4]})
	saved, err := restarted.loadStoredSession(scope, stored.SessionID)
	if err != nil || saved.EditedMessagePins == nil {
		t.Fatalf("pending edit lost: %+v, %v", saved, err)
	}
	fail = false
	if _, err := restarted.SendMessageInSession("book", scope.BookPath, stored.SessionID, "updated question", nil); err != nil {
		t.Fatal(err)
	}
	saved, err = restarted.loadStoredSession(scope, stored.SessionID)
	if err != nil || saved.StateTip == "" || saved.StateTip == "node1" {
		t.Fatalf("missing replacement: %+v %v", saved, err)
	}
	for i := 1; i <= 3; i++ {
		pins[i].NodeID = saved.StateTip
	}
	pins[1].Note = "updated question"
	pins[2].Note = "updated answer"
	pins[3].Note = "updated answer"
	assertPins(t, scope.BookPath, pins)
	saved, err = restarted.loadStoredSession(scope, stored.SessionID)
	if err != nil || saved.EditedMessagePins != nil || saved.PendingAnnotationSync != nil {
		t.Fatalf("pending edit not cleared: %+v, %v", saved, err)
	}
}

func TestPendingPinSynchronizationReplaysOnLoad(t *testing.T) {
	service, scope, stored, pins := annotationSession(t)
	from := 2
	stored.PendingAnnotationSync = &annotationSync{RemoveFrom: &from}
	// Simulate interruption after the session was saved, before the pin file changed.
	if err := scope.session(stored.SessionID).Save(stored); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		saved, err := service.loadStoredSession(scope, stored.SessionID)
		if err != nil || saved.PendingAnnotationSync != nil {
			t.Fatalf("replay: %+v, %v", saved, err)
		}
		assertPins(t, scope.BookPath, []book.Annotation{pins[0], pins[4]})
	}
}

func TestRollbackMultipleRoundsRemovesAllSessionPins(t *testing.T) {
	service, scope, stored, pins := annotationSession(t)
	count, err := service.RollbackSessionMessages("book", scope.BookPath, stored.SessionID, 5)
	if err != nil || count != 2 {
		t.Fatalf("rollback = %d, %v", count, err)
	}
	assertPins(t, scope.BookPath, []book.Annotation{pins[4]})
}

func TestPinRestoreReplaysWithoutDuplicatesAndIgnoresInvalidPositions(t *testing.T) {
	service, scope, stored, pins := annotationSession(t)
	if _, err := service.PrepareSessionMessageEdit("book", scope.BookPath, stored.SessionID); err != nil {
		t.Fatal(err)
	}
	saved, err := service.loadStoredSession(scope, stored.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	// Old dangling pins must never cause an index panic or attach to another turn.
	saved.EditedMessagePins.Pins = append(saved.EditedMessagePins.Pins, book.Annotation{ID: "dangling", MessageIndex: 100})
	if err := saved.completeTurn(scope, PDFQuestion{ParentID: "node0", Message: "changed"}, ChatMessageRecord{Content: "changed answer"}, `{"turns":[{"user":{"role":"user","content":"changed"},"assistant":{"role":"assistant","content":"changed answer"}}]}`, time.Now()); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		pins[i].NodeID = saved.StateTip
	}
	if err := service.persistSession(scope, saved); err != nil {
		t.Fatal(err)
	}
	pins[1].Note = "changed"
	pins[2].Note = "changed answer"
	pins[3].Note = "changed answer"
	// Simulate interruption after applying the upsert but before clearing its journal.
	saved.PendingAnnotationSync = &annotationSync{Upserts: pins[1:4]}
	if err := scope.session(saved.SessionID).Save(saved); err != nil {
		t.Fatal(err)
	}
	if _, err := service.loadStoredSession(scope, saved.SessionID); err != nil {
		t.Fatal(err)
	}
	assertPins(t, scope.BookPath, pins)
}
