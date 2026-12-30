package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	openai "github.com/sashabaranov/go-openai"
	"hreader/llmkit"
	"hreader/services/config"
)

func TestPromptOverridesApplyToExistingSessionsWithoutEnteringSnapshots(t *testing.T) {
	dir, _ := isolatedAPIConfig(t)
	path := filepath.Join(dir, "reading.pdf")
	if err := os.WriteFile(path, []byte("synthetic"), 0600); err != nil {
		t.Fatal(err)
	}
	requests := make(chan openai.ChatCompletionRequest, 10)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req openai.ChatCompletionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		requests <- req
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"QA"}}]}`)
	}))
	defer server.Close()
	client, err := llmkit.NewClient(llmkit.Config{APIKey: "synthetic", Model: "qa", BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	service := &ChatService{sidebar: apiRoute{client: client}, inline: apiRoute{client: client}}
	session, err := service.CreateSession(chatScopeBook, path, "Saved QA")
	if err != nil {
		t.Fatal(err)
	}
	thread, err := service.CreateInlineConversation(path, InlineAnchor{PageNum: 1, X: .2, Y: .5, Quote: "test quote"})
	if err != nil {
		t.Fatal(err)
	}
	prompts := &config.PromptService{}
	const a = "QA-sidebar-role\n$A$"
	const b = "QA-inline-role\n$B$"
	assertRole := func(want, other string) {
		t.Helper()
		req := <-requests
		if len(req.Messages) < 2 || req.Messages[0].Role != "system" || !strings.HasPrefix(req.Messages[0].Content, want) ||
			strings.Contains(req.Messages[0].Content, other) || strings.Contains(req.Messages[0].Content, "TRACE_STATE") {
			t.Fatalf("unexpected role: %+v", req.Messages)
		}
	}
	for _, tc := range []struct {
		settings        map[string]string
		sidebar, inline string
	}{
		{map[string]string{}, defaultSidebarPrompt, defaultInlinePrompt},
		{map[string]string{"hreader.sidebarSystemPrompt": a, "hreader.inlineSystemPrompt": b}, a, b},
		{map[string]string{"hreader.inlineSystemPrompt": b}, defaultSidebarPrompt, b},
	} {
		for entry, key := range map[string]string{"sidebar": config.LegacySidebarPrompt, "inline": config.LegacyInlinePrompt} {
			var value *string
			if text, ok := tc.settings[key]; ok {
				value = &text
			}
			if _, err := prompts.Save(entry, value); err != nil {
				t.Fatal(err)
			}
		}
		if _, err = service.SendMessageInSession(chatScopeBook, path, session.SessionID, "hello", nil); err != nil {
			t.Fatal(err)
		}
		assertRole(tc.sidebar, tc.inline)
		if _, err = service.SendInlineQuestion(context.Background(), path, thread.ID, "explain"); err != nil {
			t.Fatal(err)
		}
		assertRole(tc.inline, tc.sidebar)
		scope, err := service.resolveScope(chatScopeBook, path)
		if err != nil {
			t.Fatal(err)
		}
		stored, err := service.loadStoredSession(scope, session.SessionID)
		if err != nil {
			t.Fatal(err)
		}
		inline, err := service.inlineSession(path, thread.ID)
		if err != nil {
			t.Fatal(err)
		}
		saved, err := loadInlineConversation(inline)
		if err != nil {
			t.Fatal(err)
		}
		for _, state := range []string{stored.LLMStateJSON, saved.LLMStateJSON} {
			if strings.Contains(state, "system_prompt") || strings.Contains(state, "QA-sidebar-role") || strings.Contains(state, "QA-inline-role") {
				t.Fatalf("device role persisted: %s", state)
			}
		}
	}
}

func TestCustomPDFRoleAndPreview(t *testing.T) {
	dir, _ := isolatedAPIConfig(t)
	path := filepath.Join(dir, "doc.pdf")
	if err := os.WriteFile(path, []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	service := &ChatService{}
	session, err := service.CreateSession(chatScopeBook, path, "QA")
	if err != nil {
		t.Fatal(err)
	}
	req := PDFQuestion{DocumentID: "doc", BookPath: path, Tools: true}
	preview := func() int {
		p, err := service.PreviewSessionQuestion(chatScopeBook, path, session.SessionID, "hello", 0, &req)
		if err != nil {
			t.Fatal(err)
		}
		return p.InputTokens
	}
	before := preview()
	custom := strings.Repeat("长", 4000)
	value := custom
	if _, err := (&config.PromptService{}).Save("sidebar", &value); err != nil {
		t.Fatal(err)
	}
	if preview() <= before {
		t.Fatal("long custom instructions not counted")
	}
	for _, vision := range []bool{false, true} {
		req.Vision = vision
		recorder := &pdfSystemPromptRecorder{}
		if _, err := service.sendPDFQuestion(context.Background(), recorder, custom, req, nil, nil); err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(recorder.system, custom) || strings.Contains(recorder.system, defaultSidebarPrompt) || !strings.Contains(recorder.system, "doc.pdf") || !strings.Contains(recorder.system, "[S1]") || strings.Contains(recorder.system, "已允许使用截图") != vision {
			t.Fatal("role or protocol mismatch")
		}
	}
}

func TestDefaultVisualExplanation(t *testing.T) {
	for _, prompt := range []string{defaultSidebarPrompt, defaultInlinePrompt} {
		for _, term := range []string{"讲解原理、结构、空间关系和函数曲线时，默认主动用 SVG 配图，不必等待用户要求。图能降低理解难度就画图；流程用 Mermaid，对比用表格。", "LaTeX", "xmlns", "viewBox", "mermaid", "引用文档时标明来源"} {
			if !strings.Contains(prompt, term) {
				t.Errorf("missing %s", term)
			}
		}
	}
}
