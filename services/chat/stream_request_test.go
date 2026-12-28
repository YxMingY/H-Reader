package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	openai "github.com/sashabaranov/go-openai"
	"hreader/llmkit"
)

func TestCancelChatQuestionBeforeSave(t *testing.T) {
	var service ChatService
	saveResult := make(chan error, 1)
	if err := service.startChatStream("stop", func(ctx context.Context) {
		<-ctx.Done()
		saveResult <- beginChatStreamSave(ctx)
	}); err != nil {
		t.Fatal(err)
	}

	if !service.CancelChatQuestion("stop") {
		t.Fatal("expected the stream to be stopped before saving")
	}
	if err := <-saveResult; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled stream reached save: %v", err)
	}
	if _, ok := service.streamRequests.Load("stop"); ok {
		t.Fatal("stop returned before stream cleanup")
	}
}

func TestCancelChatQuestionAfterSaveStarts(t *testing.T) {
	var service ChatService
	saveStarted := make(chan error, 1)
	release := make(chan struct{})
	defer close(release)
	if err := service.startChatStream("save", func(ctx context.Context) {
		saveStarted <- beginChatStreamSave(ctx)
		<-release
	}); err != nil {
		t.Fatal(err)
	}

	if err := <-saveStarted; err != nil {
		t.Fatal(err)
	}
	if service.CancelChatQuestion("save") {
		t.Fatal("a round already being saved cannot be stopped")
	}
}

// The sidebar server will not finish until the separate PDF thread has
// completed. A shared lock held across a network request deadlocks this test.
func TestPDFInlineDuringSidebarStream(t *testing.T) {
	dir, _ := isolatedAPIConfig(t)
	path := filepath.Join(dir, "book.pdf")
	if err := os.WriteFile(path, []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	inlineStarted := make(chan struct{})
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req openai.ChatCompletionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		switch req.Messages[len(req.Messages)-1].Content {
		case "sidebar":
			close(started)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		case "cancel":
			close(inlineStarted)
			<-r.Context().Done()
			return
		}
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"answer\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer api.Close()
	client, err := llmkit.NewClient(llmkit.Config{Provider: llmkit.ProviderOpenAI, APIKey: "test", Model: "test", BaseURL: api.URL})
	if err != nil {
		t.Fatal(err)
	}
	service := &ChatService{sidebar: apiRoute{client: client}, inline: apiRoute{client: client}}
	session, err := service.CreateSession("book", path, "Test")
	if err != nil {
		t.Fatal(err)
	}
	thread, err := service.CreateInlineConversation(path, InlineAnchor{PageNum: 1})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	done := make(chan string, 1)
	wg.Go(func() {
		q := PDFQuestion{Message: "sidebar", SessionID: session.SessionID, BookPath: path}
		service.runSessionQuestion(ctx, "book", path, q, false, func(name string, data any) {
			if name == "chat_done" || name == "chat_stream_error" {
				done <- name
			}
		})
	})
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("sidebar did not reach server")
	}
	send := func(ctx context.Context, text string) error {
		_, err := service.sendInlineQuestionWithPDF(ctx, path, thread.ID, text, nil, func(streamChunk) {}, nil)
		return err
	}
	abort, stop := context.WithCancel(ctx)
	defer stop()
	result := make(chan error, 1)
	wg.Go(func() { result <- send(abort, "cancel") })
	select {
	case <-inlineStarted:
	case err := <-result:
		t.Fatalf("unexpected inline result: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("inline blocked by sidebar")
	}
	if err := send(ctx, "duplicate"); err == nil || !strings.Contains(err.Error(), "正在处理") {
		t.Fatalf("duplicate accepted: %v", err)
	}
	stop()
	if err := <-result; err == nil {
		t.Fatal("cancelled inline succeeded")
	}
	before := time.Now()
	wg.Go(func() { result <- send(ctx, "quick") })
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("inline completed in %v while sidebar still blocked", time.Since(before))
	case <-time.After(2 * time.Second):
		t.Fatal("second inline blocked")
	}
	close(release)
	if event := <-done; event != "chat_done" {
		t.Fatalf("inline cancellation interrupted sidebar: %s", event)
	}
}
