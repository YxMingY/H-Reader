package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"hreader/llmkit"
	"hreader/services/book"
	"hreader/services/config"
	"hreader/services/database"
	"hreader/services/storage"

	openai "github.com/sashabaranov/go-openai"
)

func TestInlineConversationPersistsFullHistoryAndSendsWindow(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("APPDATA", dir)
	t.Setenv("USERPROFILE", dir)
	t.Chdir(dir)
	if err := config.InitializeStorage(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	bookPath := filepath.Join(dir, "paper.pdf")
	if err := os.WriteFile(bookPath, []byte("sample paper"), 0600); err != nil {
		t.Fatal(err)
	}

	requests := make(chan openai.ChatCompletionRequest, 8)
	var beforeReply func()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request openai.ChatCompletionRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if beforeReply != nil {
			beforeReply()
		}
		requests <- request
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"示例回答"}}]}`)
	}))
	defer api.Close()

	client, err := llmkit.NewClient(llmkit.Config{Provider: llmkit.ProviderOpenAI, APIKey: "test", Model: "test-model", BaseURL: api.URL})
	if err != nil {
		t.Fatal(err)
	}
	service := &ChatService{inline: apiRoute{client: client}}
	anchor := InlineAnchor{PageNum: 2, X: 0.25, Y: 0.5, Quote: "independent samples", Selection: &PDFAnchor{Regions: []PDFRegion{{Page: 2, CoordinateSpace: "percent", Rects: [][4]float64{{10, 12, 50, 15}}}}}}
	thread, err := service.CreateInlineConversation(bookPath, anchor)
	if err != nil {
		t.Fatal(err)
	}
	beforeReply = func() {
		if err := service.SetInlineUnderlineHidden(bookPath, thread.ID, true); err != nil {
			t.Error(err)
		}
	}
	for round := 1; round <= 8; round++ {
		if _, err := service.SendInlineQuestion(context.Background(), bookPath, thread.ID, fmt.Sprintf("question %d", round)); err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
	}

	for round := 1; round <= 8; round++ {
		req := <-requests
		if req.Messages[0].Role != "system" || !strings.Contains(req.Messages[0].Content, anchor.Quote) {
			t.Errorf("round %d lost the selected excerpt", round)
		}
		window := min(round-1, inlineWindowRounds)
		if got, want := len(req.Messages), 2+2*window; got != want {
			t.Fatalf("round %d: sent %d messages, want %d", round, got, want)
		}
		if got := req.Messages[1].Content; got != fmt.Sprintf("question %d", round-window) {
			t.Errorf("round %d: first retained question was %q", round, got)
		}
	}

	reopened := &ChatService{}
	markers, err := reopened.ListInlineConversations(bookPath)
	if err != nil || len(markers) != 1 || markers[0].ID != thread.ID || markers[0].PageNum != anchor.PageNum || !markers[0].UnderlineHidden || markers[0].Selection == nil || len(markers[0].Selection.Regions) != 1 {
		t.Fatalf("marker not recovered: %+v, %v", markers, err)
	}
	if markers[0].Quote != anchor.Quote || len(markers[0].Questions) != 8 || markers[0].Questions[7] != "question 8" {
		t.Fatalf("incorrect marker search content: %+v", markers[0])
	}
	saved, err := reopened.LoadInlineConversation(bookPath, thread.ID)
	if err != nil || !saved.Anchor.UnderlineHidden || saved.Anchor.Quote != anchor.Quote || len(saved.Messages) != 16 || saved.Messages[0].Content != "question 1" {
		t.Fatalf("full transcript not recovered: %+v, %v", saved, err)
	}
}

func TestInlineStreamSendsAndPersistsImages(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("APPDATA", dir)
	t.Setenv("USERPROFILE", dir)
	t.Chdir(dir)
	if err := config.InitializeStorage(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	bookPath := filepath.Join(dir, "paper.pdf")
	if err := os.WriteFile(bookPath, []byte("sample paper"), 0600); err != nil {
		t.Fatal(err)
	}

	requests := make(chan openai.ChatCompletionRequest, 1)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request openai.ChatCompletionRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		requests <- request
		w.Header().Set("Content-Type", "text/event-stream")
		if request.Messages[len(request.Messages)-1].Content == "请继续回答" {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Continued answer\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
			return
		}
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Formula $x\"}}]}\n\n")
		w.(http.Flusher).Flush()
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"^2$.\"},\"finish_reason\":\"length\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer api.Close()

	client, err := llmkit.NewClient(llmkit.Config{Provider: llmkit.ProviderOpenAI, APIKey: "test", Model: "test-model", BaseURL: api.URL})
	if err != nil {
		t.Fatal(err)
	}
	service := &ChatService{inline: apiRoute{client: client}}
	thread, err := service.CreateInlineConversation(bookPath, InlineAnchor{PageNum: 1, X: 0.25, Y: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	const image = "data:image/jpeg;base64,/9j/2Q=="
	var changes []database.CommittedChanges
	unsubscribe := database.OnCommittedChanges(func(change database.CommittedChanges) { changes = append(changes, change) })
	defer unsubscribe()
	var chunks []string
	_, err = service.sendInlineQuestionWithPDF(context.Background(), bookPath, thread.ID, "", []string{image}, func(chunk streamChunk) {
		chunks = append(chunks, chunk.Text)
		if len(changes) != 0 {
			t.Error("an incomplete streamed answer triggered synchronization")
		}
	}, nil)
	if len(changes) != 1 || !changes[0].Content {
		t.Fatalf("expect one portable change after the complete answer: %+v", changes)
	}
	if err != nil || len(chunks) != 2 || chunks[0] != "Formula $x" || chunks[1] != "^2$." {
		t.Fatalf("unexpected streamed chunks %q, %v", chunks, err)
	}

	request := <-requests
	if request.MaxTokens != 16384 {
		t.Fatalf("inline output limit = %d, want 16384", request.MaxTokens)
	}
	parts := request.Messages[len(request.Messages)-1].MultiContent
	if !request.Stream || len(parts) != 2 || parts[0].ImageURL == nil || parts[0].ImageURL.URL != image || parts[1].Text != "请解释图片" {
		t.Fatalf("unexpected streamed request: %+v", request)
	}

	saved, err := (&ChatService{}).LoadInlineConversation(bookPath, thread.ID)
	if err != nil || len(saved.Messages) != 2 || saved.Messages[0].Content != "请解释图片" ||
		len(saved.Messages[0].Attachments) != 1 || saved.Messages[0].Attachments[0] != image ||
		saved.Messages[1].Content != "Formula $x^2$." || saved.Messages[1].AnswerStatus != "length" {
		t.Fatalf("unexpected saved transcript: %+v, %v", saved.Messages, err)
	}
	continued, err := service.sendInlineQuestionWithPDF(context.Background(), bookPath, thread.ID, "请继续回答", nil, func(streamChunk) {}, nil)
	if err != nil || len(continued.Messages) != 4 || continued.Messages[1].AnswerStatus != "length" ||
		continued.Messages[3].Content != "Continued answer" || continued.Messages[3].AnswerStatus != "" {
		t.Fatalf("unexpected continued transcript: %+v, %v", continued.Messages, err)
	}
	request = <-requests
	if n := len(request.Messages); n < 3 || request.Messages[n-2].Role != "assistant" || request.Messages[n-2].Content != "Formula $x^2$." || len(request.Tools) != 0 {
		t.Fatalf("continuation did not reuse the previous answer without tools: %+v", request)
	}
	if _, err = service.RollbackInlineRound(bookPath, thread.ID, 4, continued.Messages[3].CreatedAt); err != nil {
		t.Fatal(err)
	}
	if _, err = service.RollbackInlineRound(bookPath, thread.ID, 2, saved.Messages[1].CreatedAt); err != nil {
		t.Fatal(err)
	}
	saved, err = service.LoadInlineConversation(bookPath, thread.ID)
	if err != nil || len(saved.Messages) != 0 || saved.ID != thread.ID {
		t.Fatalf("rollback: %+v %v", saved, err)
	}
}

func TestDeleteInlineConversationKeepsNotesEditableAfterRestart(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("APPDATA", dir)
	t.Setenv("USERPROFILE", dir)
	t.Chdir(dir)
	if err := config.InitializeStorage(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	t.Chdir(dir)
	home, err := os.UserHomeDir()
	if err != nil || home != dir {
		t.Fatalf("refusing to use a non-test home: %q, %v", home, err)
	}
	bookPath := filepath.Join(dir, "paper.pdf")
	if err := os.WriteFile(bookPath, []byte("sample paper"), 0600); err != nil {
		t.Fatal(err)
	}

	notes := &book.NoteService{}
	service := &ChatService{}
	anchor := InlineAnchor{PageNum: 1, X: 0.5, Y: 0.5, Quote: "excerpt"}
	removed, err := service.CreateInlineConversation(bookPath, anchor)
	if err != nil {
		t.Fatal(err)
	}
	other, err := service.CreateInlineConversation(bookPath, anchor)
	if err != nil {
		t.Fatal(err)
	}
	note := func(id, threadID string) book.Note {
		t.Helper()
		saved, err := notes.SaveNote(bookPath, book.Note{
			ID: id, Text: "kept note " + id, Quote: "original quote", PageNum: 1, X: 0.5, Y: 0.5,
			InlineConversationID: threadID,
		})
		if err != nil {
			t.Fatal(err)
		}
		return saved
	}
	first := note("first", removed.ID)
	second := note("second", removed.ID)
	unrelated := note("unrelated", other.ID)

	path, err := service.inlineSession(bookPath, removed.ID)
	if err != nil {
		t.Fatal(err)
	}
	service.inlineRequests.Store(path, struct{}{})
	if err := service.DeleteInlineConversation(bookPath, removed.ID); err == nil {
		t.Fatal("deleting a busy conversation succeeded")
	}
	service.inlineRequests.Delete(path)

	// Force the session delete to fail after detaching notes inside the transaction.
	dbPath, _ := storage.Path("data", "hreader.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("CREATE TRIGGER reject_delete BEFORE DELETE ON chat_sessions BEGIN SELECT RAISE(ABORT,'test failure'); END"); err != nil {
		t.Fatal(err)
	}
	if err = service.DeleteInlineConversation(bookPath, removed.ID); err == nil {
		t.Fatal("expected deletion to fail")
	}
	preserved, err := notes.GetNotes(bookPath)
	if err != nil || len(preserved) != 3 || !reflect.DeepEqual(preserved[0], first) || !reflect.DeepEqual(preserved[1], second) || !reflect.DeepEqual(preserved[2], unrelated) {
		t.Fatalf("failed deletion modified notes: %+v, %v", preserved, err)
	}
	if _, err = db.Exec("DROP TRIGGER reject_delete"); err != nil {
		t.Fatal(err)
	}
	if err := service.DeleteInlineConversation(bookPath, removed.ID); err != nil {
		t.Fatal(err)
	}
	if err := path.Load(&storedInlineConversation{}); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted conversation should be absent: %v", err)
	}
	reopened := &ChatService{}
	markers, err := reopened.ListInlineConversations(bookPath)
	if err != nil || len(markers) != 1 || markers[0].ID != other.ID {
		t.Fatalf("deletion affected the wrong markers: %+v, %v", markers, err)
	}
	saved, err := notes.GetNotes(bookPath)
	wantFirst, wantSecond := first, second
	wantFirst.InlineConversationID, wantSecond.InlineConversationID = "", ""
	if err != nil || len(saved) != 3 || !reflect.DeepEqual(saved[0], wantFirst) || !reflect.DeepEqual(saved[1], wantSecond) || !reflect.DeepEqual(saved[2], unrelated) {
		t.Fatalf("deletion affected note text or anchors: %+v, %v", saved, err)
	}

	// A stale editing draft must not restore the removed link.
	first.Text = "edited after restart"
	edited, err := notes.SaveNote(bookPath, first)
	if err != nil || edited.Text != first.Text || edited.InlineConversationID != "" {
		t.Fatalf("could not save the original note without restoring its link: %+v, %v", edited, err)
	}
}
