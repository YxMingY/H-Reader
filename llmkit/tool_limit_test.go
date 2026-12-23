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

func TestToolLimitFinalizesAndPreservesHistory(t *testing.T) {
	for _, tc := range []struct {
		name          string
		batch         bool
		invalidFinals int
		invalidKind   string
	}{
		{name: "twelve_sequential_calls"},
		{name: "thirteen_calls_in_one_batch", batch: true},
		{name: "corrects_extra_call", invalidFinals: 1, invalidKind: "call"},
		{name: "repeated_calls_save_fallback", invalidFinals: 2, invalidKind: "call"},
		{name: "repeated_dsml_saves_fallback", invalidFinals: 2, invalidKind: "dsml"},
		{name: "empty_answers_save_fallback", invalidFinals: 2, invalidKind: "empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests []openai.ChatCompletionRequest
			var executed, finalRequests int
			var followingUp bool
			config := openai.DefaultConfig("synthetic-key")
			config.HTTPClient = &http.Client{Transport: toolTestTransport(func(request *http.Request) (*http.Response, error) {
				var body openai.ChatCompletionRequest
				if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
					return nil, err
				}
				requests = append(requests, body)
				if len(requests) > 16 {
					return nil, fmt.Errorf("unbounded final-answer retry")
				}
				reply := openai.ChatCompletionMessage{Content: "Answer using saved evidence."}
				if !followingUp && len(body.Tools) > 0 {
					count := 1
					if tc.batch {
						count = 13
					}
					for index := 0; index < count; index++ {
						reply.ToolCalls = append(reply.ToolCalls, openai.ToolCall{
							Index: &index, ID: fmt.Sprintf("call_%d_%d", len(requests), index), Type: openai.ToolTypeFunction,
							Function: openai.FunctionCall{Name: "read", Arguments: `{}`},
						})
					}
					reply.Content = ""
				} else if !followingUp {
					finalRequests++
					if finalRequests <= tc.invalidFinals {
						switch tc.invalidKind {
						case "call":
							reply = openai.ChatCompletionMessage{ToolCalls: []openai.ToolCall{{ID: "forbidden", Type: openai.ToolTypeFunction, Function: openai.FunctionCall{Name: "read", Arguments: `{}`}}}}
						case "dsml":
							reply.Content = "<｜｜DSML｜｜calls>"
						case "empty":
							reply.Content = ""
						}
					}
				}
				encoded, _ := json.Marshal(reply)
				stream := fmt.Sprintf("data: {\"choices\":[{\"delta\":%s}]}\n\ndata: [DONE]\n\n", encoded)
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(stream))}, nil
			})}
			client := &Client{client: openai.NewClientWithConfig(config), model: "test"}
			conv := client.NewTracedConversation(nil)
			conv.SetMaxTokens(200)
			conv.AddText("Read the PDF and explain it.")
			registry := ToolRegistry{}
			if err := registry.Register(Tool{Name: "read", Parameters: json.RawMessage(`{"type":"object"}`), Run: func(context.Context, json.RawMessage) (ToolResult, error) {
				executed++
				return ToolResult{Text: fmt.Sprintf("Evidence %d", executed)}, nil
			}}); err != nil {
				t.Fatal(err)
			}
			var answer strings.Builder
			var finalizing bool
			err := conv.SendToolStream(context.Background(), ToolStreamOptions{
				Registry: registry, Allowed: []string{"read"}, MaxCalls: 12,
				OnProgress: func(progress ToolStreamProgress) {
					finalizing = finalizing || progress.Phase == ToolStreamFinalizing
					if progress.DiscardText {
						answer.Reset()
					}
				},
			}, func(chunk string) error { answer.WriteString(chunk); return nil })
			want := "Answer using saved evidence."
			if tc.invalidFinals == 2 {
				want = toolLimitFallback
			}
			if err != nil || executed != 12 || answer.String() != want || !finalizing {
				t.Fatalf("err=%v executed=%d answer=%q finalizing=%v", err, executed, answer.String(), finalizing)
			}
			for index := 1; index < len(requests); index++ {
				previous, current := requests[index-1], requests[index]
				if len(current.Tools) > 0 && (!reflect.DeepEqual(previous.Tools, current.Tools) || !reflect.DeepEqual(previous.Messages, current.Messages[:len(previous.Messages)])) {
					t.Fatal("reading changed the previous request prefix")
				}
			}
			firstFinalIndex := 12
			if tc.batch {
				firstFinalIndex = 1
			}
			firstFinal := requests[firstFinalIndex]
			if len(firstFinal.Tools) != 0 || firstFinal.Messages[len(firstFinal.Messages)-1].Content != toolLimitInstruction {
				t.Fatal("final request retained tools or omitted closing instruction")
			}
			messages := conv.turns[0].ToolMessages
			calls, results, rejected := 0, 0, 0
			for _, message := range messages {
				calls += len(message.ToolCalls)
				if message.Role == openai.ChatMessageRoleTool {
					results++
					if message.Content == toolLimitResult {
						rejected++
					}
				}
				if message.Content == toolLimitInstruction || message.Content == finalAnswerInstruction {
					t.Fatal("temporary closing instruction leaked into saved tool history")
				}
			}
			wantCalls := 12
			if tc.batch {
				wantCalls = 13
			}
			if calls != wantCalls || results != calls || rejected != wantCalls-12 {
				t.Fatalf("unpaired history: calls=%d results=%d rejected=%d", calls, results, rejected)
			}
			saved, err := conv.ExportJSON()
			if err != nil || strings.Contains(saved, "forbidden") || strings.Contains(saved, "DSML") {
				t.Fatalf("invalid saved turn: %v", err)
			}
			restored := client.NewTracedConversation(nil)
			if err := restored.ImportJSON(saved); err != nil {
				t.Fatal(err)
			}
			followingUp = true
			restored.AddText("Explain the evidence you read earlier.")
			if err := restored.SendToolStream(context.Background(), ToolStreamOptions{Registry: registry, Allowed: []string{"read"}, MaxCalls: 12}, func(string) error { return nil }); err != nil {
				t.Fatal(err)
			}
			last, _ := json.Marshal(requests[len(requests)-1].Messages)
			if !strings.Contains(string(last), "Evidence 12") || len(restored.turns) != 2 || len(requests[len(requests)-1].Tools) == 0 {
				t.Fatal("follow-up lost the completed tool history")
			}
		})
	}
}

func TestToolContextLimitStillStreamsFinalAnswer(t *testing.T) {
	firstChunk := make(chan struct{})
	var requests []openai.ChatCompletionRequest
	config := openai.DefaultConfig("synthetic-key")
	config.HTTPClient = &http.Client{Transport: toolTestTransport(func(request *http.Request) (*http.Response, error) {
		var body openai.ChatCompletionRequest
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			return nil, err
		}
		requests = append(requests, body)
		if len(requests) == 1 {
			stream := "data: " + `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"read_1","type":"function","function":{"name":"read","arguments":"{}"}}]}}]}` + "\n\ndata: [DONE]\n\n"
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(stream))}, nil
		}
		if len(requests) != 2 || len(body.Tools) != 0 || body.Messages[len(body.Messages)-1].Content != toolLimitInstruction {
			return nil, fmt.Errorf("context limit did not enter final-answer phase")
		}
		reader, writer := io.Pipe()
		go func() {
			defer writer.Close()
			_, _ = io.WriteString(writer, "data: "+`{"choices":[{"delta":{"content":"Based on "}}]}`+"\n\n")
			select {
			case <-firstChunk:
				_, _ = io.WriteString(writer, "data: "+`{"choices":[{"delta":{"content":"the evidence."}}]}`+"\n\ndata: [DONE]\n\n")
			case <-time.After(2 * time.Second):
				_ = writer.CloseWithError(fmt.Errorf("final answer was buffered instead of streamed"))
			}
		}()
		return &http.Response{StatusCode: 200, Body: reader}, nil
	})}
	client := &Client{client: openai.NewClientWithConfig(config), model: "test"}
	conv := client.NewConversation()
	conv.SetMaxTokens(128)
	conv.AddText("Explain this.")
	registry := ToolRegistry{}
	if err := registry.Register(Tool{Name: "read", Parameters: json.RawMessage(`{"type":"object"}`), Run: func(context.Context, json.RawMessage) (ToolResult, error) {
		return ToolResult{Text: strings.Repeat("E", 2600)}, nil
	}}); err != nil {
		t.Fatal(err)
	}
	var answer strings.Builder
	err := conv.sendToolStream(context.Background(), ToolStreamOptions{
		Registry: registry, Allowed: []string{"read"}, MaxCalls: 12, OnProgress: func(ToolStreamProgress) {},
	}, 2048, func(chunk string) error {
		if answer.Len() == 0 {
			close(firstChunk)
		}
		answer.WriteString(chunk)
		return nil
	})
	if err != nil || answer.String() != "Based on the evidence." || len(conv.turns) != 1 {
		t.Fatalf("answer=%q err=%v saved=%d", answer.String(), err, len(conv.turns))
	}
}

func TestToolRepeatGuard(t *testing.T) {
	var g toolRepeatGuard
	a, b := json.RawMessage(`{"page":2,"offset":0}`), json.RawMessage(`{ "offset":0, "page":2 }`)
	if g.repeated("read", a) || g.repeated("read", b) || !g.repeated("read", a) || !g.repeated("read", b) {
		t.Fatal("identical requests must be blocked starting from the third")
	}
	if g.repeated("render", a) || g.repeated("render", a) || g.repeated("render", json.RawMessage(`{"page":3}`)) {
		t.Fatal("new tools and arguments must reset the count")
	}
}
