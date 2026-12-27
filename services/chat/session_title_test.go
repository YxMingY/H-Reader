package chat

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"hreader/llmkit"

	openai "github.com/sashabaranov/go-openai"
)

func TestSessionTitleGenerationAndFallback(t *testing.T) {
	isolatedAPIConfig(t)
	for _, outcome := range []string{"success", "manual rename", "timeout"} {
		t.Run(outcome, func(t *testing.T) {
			started := make(chan openai.ChatCompletionRequest, 1)
			release := make(chan struct{}, 1)
			cancelled := make(chan struct{}, 1)
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request openai.ChatCompletionRequest
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				started <- request
				select {
				case <-release:
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"PDF 查阅范围"}}]}`)
				case <-r.Context().Done():
					cancelled <- struct{}{}
				}
			}))
			defer api.Close()
			defer close(release)

			client, err := llmkit.NewClient(llmkit.Config{
				Provider: llmkit.ProviderOpenAI, BaseURL: api.URL, APIKey: "qa", Model: "qa-sidebar",
			})
			if err != nil {
				t.Fatal(err)
			}
			service := &ChatService{}
			summary, err := service.CreateSession("library", "", "")
			if err != nil {
				t.Fatal(err)
			}
			scope, err := service.resolveScope("library", "")
			if err != nil {
				t.Fatal(err)
			}
			stored, err := service.loadStoredSession(scope, summary.SessionID)
			if err != nil {
				t.Fatal(err)
			}
			stored.Title = "How does it read?"
			stored.Messages = []ChatMessageRecord{
				{NodeID: "a", Role: "user", Content: "How does it read?"},
				{NodeID: "a", Role: "assistant", Content: "It can read a half page.", CreatedAt: "first-reply"},
			}
			stored.MessageCount = 2
			if err := service.persistSession(scope, stored); err != nil {
				t.Fatal(err)
			}
			job := sessionTitleJob{client: client, scope: scope, sessionID: summary.SessionID,
				fallback: stored.Title, firstReplyAt: "first-reply", question: stored.Messages[0].Content, answer: stored.Messages[1].Content}
			result := make(chan string, 1)
			go func() { result <- service.generateSessionTitle(job) }()
			select {
			case request := <-started:
				if request.Stream || request.Model != "qa-sidebar" || len(request.Messages) != 2 ||
					!strings.Contains(request.Messages[1].Content, job.question) ||
					!strings.Contains(request.Messages[1].Content, job.answer) {
					t.Fatalf("unexpected title request: %+v", request)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("model did not receive a title request")
			}
			if outcome == "manual rename" {
				// Even choosing the exact fallback text explicitly must win.
				if err := service.UpdateSessionTitle("library", "", summary.SessionID, job.fallback); err != nil {
					t.Fatal(err)
				}
			}
			if outcome != "timeout" {
				release <- struct{}{}
			}
			want := ""
			if outcome == "success" {
				want = "PDF 查阅范围"
			}
			select {
			case got := <-result:
				if got != want {
					t.Fatalf("generated title = %q, want %q", got, want)
				}
			case <-time.After(sessionTitleTimeout + 2*time.Second):
				t.Fatal("title generation did not finish")
			}
			if outcome == "timeout" {
				select {
				case <-cancelled:
				case <-time.After(2 * time.Second):
					t.Fatal("timed-out model request was not cancelled")
				}
			}
			reopened, err := (&ChatService{}).LoadSession("library", "", summary.SessionID)
			if outcome != "success" {
				want = job.fallback
			}
			if err != nil || reopened.Summary.Title != want || len(reopened.Messages) != 2 {
				t.Fatalf("unexpected reopened session: %+v, %v", reopened, err)
			}
		})
	}
}
