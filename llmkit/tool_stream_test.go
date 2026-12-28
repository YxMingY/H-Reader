package llmkit

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	openai "github.com/sashabaranov/go-openai"
)

type toolTestTransport func(*http.Request) (*http.Response, error)

func (f toolTestTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestToolStreamKeepsStableDefinitionsAndSavesToolTurn(t *testing.T) {
	var requests []openai.ChatCompletionRequest
	config := openai.DefaultConfig("test-key")
	config.HTTPClient = &http.Client{Transport: toolTestTransport(func(request *http.Request) (*http.Response, error) {
		var body openai.ChatCompletionRequest
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			return nil, err
		}
		requests = append(requests, body)
		var deltas []string
		switch len(requests) {
		case 1:
			deltas = []string{
				`{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"search_pdf","arguments":"{\"query\":"}}]}`,
				`{"tool_calls":[{"index":0,"function":{"arguments":"\"mass\"}"}}]}`,
			}
		case 2:
			deltas = []string{`{"reasoning_content":"private"}`, `{"reasoning_content":"more"}`, `{"content":"See page 8 [S1]."}`}
		default:
			return nil, fmt.Errorf("unexpected request")
		}
		var stream strings.Builder
		for _, delta := range deltas {
			fmt.Fprintf(&stream, "data: {\"choices\":[{\"delta\":%s}]}\n\n", delta)
		}
		stream.WriteString("data: [DONE]\n\n")
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(stream.String()))}, nil
	})}
	client := &Client{client: openai.NewClientWithConfig(config), model: "test-model"}
	conv := client.NewBudgetConversation()
	conv.SetSystemPrompt("Current PDF is available through tools.")
	conv.AddText("Where is mass defined?")
	registry := make(ToolRegistry)
	err := registry.Register(Tool{Name: "search_pdf", Parameters: json.RawMessage(`{"type":"object"}`), Run: func(_ context.Context, args json.RawMessage) (ToolResult, error) {
		if string(args) != `{"query":"mass"}` {
			t.Fatalf("incorrect tool arguments: %s", args)
		}
		return ToolResult{Text: "[S1] PDF page 8 contains the definition"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	var answer strings.Builder
	var phases []ToolStreamPhase
	err = conv.SendToolStream(context.Background(), ToolStreamOptions{
		Registry: registry, Allowed: []string{"search_pdf"}, Evidence: "Initial selection", MaxCalls: 4,
		OnProgress: func(p ToolStreamProgress) {
			phases = append(phases, p.Phase)
			if p.Narration != "" {
				t.Fatal("unexpected reasoning in progress")
			}
		},
	}, func(chunk string) error {
		answer.WriteString(chunk)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(phases, []ToolStreamPhase{ToolStreamCalling, ToolStreamReading, ToolStreamWaiting, ToolStreamThinking}) {
		t.Fatalf("unexpected phases: %v", phases)
	}
	if len(requests) != 2 || answer.String() != "See page 8 [S1]." {
		t.Fatalf("unexpected exchange: %d requests, %q", len(requests), answer.String())
	}
	first, second := requests[0], requests[1]
	for _, request := range requests {
		if !strings.Contains(request.Messages[0].Content, "Current PDF is available through tools.") {
			t.Fatal("tool round lost fixed system instructions")
		}
	}
	if !reflect.DeepEqual(first.Tools, second.Tools) || !reflect.DeepEqual(first.Messages, second.Messages[:len(first.Messages)]) {
		t.Fatal("second request changed the first request's prefix")
	}
	result := second.Messages[len(second.Messages)-1]
	if result.ToolCallID != "call_1" || !strings.Contains(result.Content, "PDF page 8") {
		t.Fatalf("invalid tool result: %+v", result)
	}
	saved, err := conv.ExportJSON()
	if err != nil || len(conv.turns) != 1 || !strings.Contains(saved, "call_1") || !strings.Contains(saved, "Initial selection") {
		t.Fatalf("unexpected saved conversation: %s, %v", saved, err)
	}
}

func TestToolStreamRecoversFromDSMLInAssistantContent(t *testing.T) {
	for _, tc := range []struct {
		name       string
		maxCalls   int
		repeatDSML bool
	}{
		{name: "tools_still_available", maxCalls: 4},
		{name: "tool_limit_reached", maxCalls: 1},
		{name: "retry_also_returns_DSML", maxCalls: 4, repeatDSML: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const evidence = "[S1] Evidence from the first PDF read"
			const answer = "Here is the explanation [S1]."
			leaked := []string{
				"Partial answer. <｜",
				"｜DSML｜｜calls>\n<｜｜DSML｜｜invoke name=\"read_pdf_region\">\n",
				"<｜｜DSML｜｜parameter name=\"page\" string=\"false\">6</｜｜DSML｜｜parameter>\n",
				"<｜｜DSML｜｜parameter name=\"rect\" string=\"false\">[0,0,300,792]</｜｜DSML｜｜parameter>\n",
				"</｜｜DSML｜｜invoke>\n</｜｜DSML｜｜calls>",
			}

			var requests []openai.ChatCompletionRequest
			config := openai.DefaultConfig("test-key")
			config.HTTPClient = &http.Client{Transport: toolTestTransport(func(request *http.Request) (*http.Response, error) {
				var body openai.ChatCompletionRequest
				if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
					return nil, err
				}
				requests = append(requests, body)

				var stream strings.Builder
				var content []string
				switch len(requests) {
				case 1:
					stream.WriteString("data: " + `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read_pdf_region","arguments":"{}"}}]}}]}` + "\n\n")
				case 2:
					content = leaked
				case 3:
					content = []string{answer}
					if tc.repeatDSML {
						content = leaked
					}
				default:
					return nil, fmt.Errorf("unexpected extra request")
				}
				for _, chunk := range content {
					encoded, _ := json.Marshal(chunk)
					fmt.Fprintf(&stream, "data: {\"choices\":[{\"delta\":{\"content\":%s}}]}\n\n", encoded)
				}
				stream.WriteString("data: [DONE]\n\n")
				return &http.Response{
					StatusCode: 200,
					Header:     http.Header{"Content-Type": {"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader(stream.String())),
				}, nil
			})}

			client := &Client{client: openai.NewClientWithConfig(config), model: "test-model"}
			conv := client.NewBudgetConversation()
			conv.AddText("Explain this passage.")
			registry := make(ToolRegistry)
			executed := 0
			err := registry.Register(Tool{
				Name: "read_pdf_region", Parameters: json.RawMessage(`{"type":"object"}`),
				Run: func(context.Context, json.RawMessage) (ToolResult, error) {
					executed++
					return ToolResult{Text: evidence}, nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			var output strings.Builder
			var emitted strings.Builder
			var phases []ToolStreamPhase
			err = conv.SendToolStream(context.Background(), ToolStreamOptions{
				Registry: registry, Allowed: []string{"read_pdf_region"}, MaxCalls: tc.maxCalls,
				OnProgress: func(progress ToolStreamProgress) {
					if progress.DiscardText {
						output.Reset()
					}
					if progress.Phase != "" {
						phases = append(phases, progress.Phase)
					}
				},
			}, func(chunk string) error {
				output.WriteString(chunk)
				emitted.WriteString(chunk)
				return nil
			})
			want := []ToolStreamPhase{ToolStreamCalling, ToolStreamReading, ToolStreamWaiting, ToolStreamRetrying}
			if tc.maxCalls == 1 {
				want = []ToolStreamPhase{ToolStreamCalling, ToolStreamReading, ToolStreamWaiting, ToolStreamFinalizing, ToolStreamFinalizing}
			}
			if !reflect.DeepEqual(phases, want) {
				t.Fatalf("unexpected progress: %v, want %v", phases, want)
			}
			if !strings.Contains(emitted.String(), "Partial answer.") || strings.Contains(emitted.String(), "DSML") ||
				strings.Contains(emitted.String(), "<｜") {
				t.Fatalf("expected only the provisional prose to stream, got %q", emitted.String())
			}
			if len(requests) != 3 || executed != 1 {
				t.Fatalf("expected one retry and only the structured call to execute, got %d requests and %d executions", len(requests), executed)
			}
			if (len(requests[1].Tools) > 0) != (tc.maxCalls > 1) || len(requests[2].Tools) != 0 {
				t.Fatal("unexpected tool availability before and during recovery")
			}
			retry := requests[2].Messages
			if len(retry) != len(requests[1].Messages)+1 || !reflect.DeepEqual(retry[:len(retry)-1], requests[1].Messages) {
				t.Fatal("retry must preserve the first tool result and exclude the malformed reply")
			}
			evidenceIndex := len(retry) - 2
			if tc.maxCalls == 1 {
				evidenceIndex--
			}
			if retry[evidenceIndex].Content != evidence || retry[len(retry)-1].Content != finalAnswerInstruction {
				t.Fatal("retry is missing the existing evidence or final answer instruction")
			}
			if tc.repeatDSML {
				if err == nil || !strings.Contains(err.Error(), "无法处理的工具指令") || output.Len() != 0 || len(conv.turns) != 0 {
					t.Fatalf("repeated leak should fail without emitting or saving: %v, %q, %+v", err, output.String(), conv.turns)
				}
				return
			}
			if err != nil || output.String() != answer || len(conv.turns) != 1 || conv.turns[0].Assistant.Content != answer {
				t.Fatalf("expected only the recovered answer to reach the UI and history: %v, %q, %+v", err, output.String(), conv.turns)
			}
			saved, err := conv.ExportJSON()
			if err != nil || strings.Contains(saved, "DSML") || strings.Contains(saved, "Partial answer.") {
				t.Fatalf("malformed reply leaked into saved history: %v, %s", err, saved)
			}
		})
	}
}

func TestPDFAnswerStreamsBeforeModelFinishes(t *testing.T) {
	firstChunk := make(chan struct{})
	config := openai.DefaultConfig("test-key")
	config.HTTPClient = &http.Client{Transport: toolTestTransport(func(_ *http.Request) (*http.Response, error) {
		reader, writer := io.Pipe()
		go func() {
			defer writer.Close()
			_, _ = io.WriteString(writer, "data: "+`{"choices":[{"delta":{"content":"Compare 1 <"}}]}`+"\n\n")
			select {
			case <-firstChunk:
				_, _ = io.WriteString(writer, "data: "+`{"choices":[{"delta":{"content":" 2."}}]}`+"\n\ndata: [DONE]\n\n")
			case <-time.After(2 * time.Second):
				_ = writer.CloseWithError(fmt.Errorf("first chunk was not streamed before the next model fragment"))
			}
		}()
		return &http.Response{StatusCode: 200, Body: reader}, nil
	})}
	client := &Client{client: openai.NewClientWithConfig(config), model: "test-model"}
	conv := client.NewConversation()
	conv.AddText("Explain the selection.")
	var actual strings.Builder
	err := conv.SendToolStream(context.Background(), ToolStreamOptions{
		Evidence: "PDF selection", OnProgress: func(ToolStreamProgress) {},
	}, func(chunk string) error {
		if actual.Len() == 0 {
			close(firstChunk)
		}
		actual.WriteString(chunk)
		return nil
	})
	if err != nil || actual.String() != "Compare 1 < 2." {
		t.Fatalf("unexpected reply: %q, %v", actual.String(), err)
	}
}

func TestPlainChatRetriesDSMLAfterPriorToolTurn(t *testing.T) {
	const evidence = "Previously read PDF page 6."
	const answer = "PDF tools are disabled for this request."
	var requests []openai.ChatCompletionRequest
	config := openai.DefaultConfig("synthetic-key")
	config.HTTPClient = &http.Client{Transport: toolTestTransport(func(request *http.Request) (*http.Response, error) {
		var body openai.ChatCompletionRequest
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			return nil, err
		}
		requests = append(requests, body)
		chunks := []string{"A provisional reply. <｜", "｜DS", "ML｜｜ calls>\n<｜｜DSML｜｜ invoke name=\"recall_tool_history\">"}
		if len(requests) == 2 {
			chunks = []string{"PDF tools are ", "disabled for this request."}
		}
		if len(requests) > 2 {
			return nil, fmt.Errorf("unexpected extra retry")
		}
		var s strings.Builder
		for _, chunk := range chunks {
			content, _ := json.Marshal(chunk)
			fmt.Fprintf(&s, "data: {\"choices\":[{\"delta\":{\"content\":%s}}]}\n\n", content)
		}
		s.WriteString("data: [DONE]\n\n")
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(s.String()))}, nil
	})}

	client := &Client{client: openai.NewClientWithConfig(config), model: "test"}
	conv := client.NewBudgetConversation()
	conv.SetContextBudget(8192, 4)
	conv.commitTurn(conversationTurn{
		User: openai.ChatCompletionMessage{Role: openai.ChatMessageRoleUser, Content: "Read page 6."},
		ToolMessages: []openai.ChatCompletionMessage{
			{Role: openai.ChatMessageRoleAssistant, ToolCalls: []openai.ToolCall{{
				ID: "old_call", Type: openai.ToolTypeFunction,
				Function: openai.FunctionCall{Name: "read_pdf_pages", Arguments: `{"start":6,"end":6}`},
			}}},
			{Role: openai.ChatMessageRoleTool, ToolCallID: "old_call", Content: evidence},
		},
		Assistant: openai.ChatCompletionMessage{Role: openai.ChatMessageRoleAssistant, Content: "I read page 6."},
	})
	conv.AddText("Do you have tools now?")

	var visible, emitted strings.Builder
	var resets int
	ctx := WithStreamRetry(context.Background(), func() {
		resets++
		visible.Reset()
	})
	err := conv.SendStream(ctx, func(chunk string) error {
		visible.WriteString(chunk)
		emitted.WriteString(chunk)
		return nil
	})
	if err != nil || resets != 1 || visible.String() != answer || len(requests) != 2 {
		t.Fatalf("reply=%q resets=%d requests=%d err=%v", visible.String(), resets, len(requests), err)
	}
	if emitted.String() != "A provisional reply. "+answer {
		t.Fatalf("unexpected emitted text: %q", emitted.String())
	}
	for _, request := range requests {
		if len(request.Tools) != 0 || len(request.Messages) < 3 || request.Messages[2].Content != evidence {
			t.Fatal("recovery did not preserve old evidence with tools disabled")
		}
	}
	if len(conv.turns) != 2 || conv.turns[1].Assistant.Content != answer || len(conv.turns[1].ToolMessages) != 0 {
		t.Fatalf("saved turn is incorrect: %+v", conv.turns)
	}
}
