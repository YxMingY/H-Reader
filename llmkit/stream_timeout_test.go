package llmkit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestStreamTimeoutsDetectFirstFrameIdleAndTotal(t *testing.T) {
	for _, tc := range []struct {
		name  string
		mode  string
		cause string
	}{
		{"first frame", "no-frame", "等待模型首包超时"},
		{"idle", "one-frame", "未返回数据"},
		{"total", "continuous", "总时长上限"},
		{"completes with activity", "finite", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			done := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				flusher := w.(http.Flusher)
				write := func(data string) {
					fmt.Fprintf(w, "data: %s\n\n", data)
					flusher.Flush()
				}
				if tc.mode != "no-frame" {
					write(`{"choices":[{"delta":{"content":"hello"}}]}`)
				} else {
					flusher.Flush()
				}
				if tc.mode == "no-frame" || tc.mode == "one-frame" {
					select {
					case <-r.Context().Done():
					case <-done:
					}
					return
				}
				ticker := time.NewTicker(20 * time.Millisecond)
				defer ticker.Stop()
				for i := 1; ; i++ {
					select {
					case <-r.Context().Done():
						return
					case <-ticker.C:
						// Frames without visible text still indicate a live stream.
						write(`{"choices":[{"delta":{}}]}`)
						if tc.mode == "finite" && i == 7 {
							write("[DONE]")
							return
						}
					}
				}
			}))
			defer server.Close()
			defer close(done)
			client, err := NewClient(Config{APIKey: "test", BaseURL: server.URL, Model: "test"})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := WithStreamTimeouts(context.Background(), 100*time.Millisecond, 85*time.Millisecond, 240*time.Millisecond)
			defer cancel()
			conv := client.NewConversation()
			conv.AddText("test")
			var reply string
			err = conv.SendStream(ctx, func(chunk string) error { reply += chunk; return nil })
			cause := context.Cause(ctx)
			if tc.cause == "" {
				if err != nil || cause != nil || reply != "hello" || len(conv.turns) != 1 {
					t.Fatalf("healthy stream failed: %v, %v, %q", err, cause, reply)
				}
				return
			}
			if err == nil || !errors.Is(cause, context.DeadlineExceeded) || !strings.Contains(cause.Error(), tc.cause) || len(conv.turns) != 0 {
				t.Fatalf("unexpected timeout: err=%v cause=%v history=%d", err, cause, len(conv.turns))
			}
		})
	}
}

func TestTimeoutsAcrossToolRounds(t *testing.T) {
	// Both tool execution and the next first frame take longer than idle.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role string `json:"role"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if req.Messages[len(req.Messages)-1].Role == "tool" {
			time.Sleep(160 * time.Millisecond)
			fmt.Fprint(w, "data: "+`{"choices":[{"delta":{"content":"ok"}}]}`+"\n\n")
		} else {
			fmt.Fprint(w, "data: "+`{"choices":[{"delta":{"content":"checking"}}]}`+"\n\n")
			fmt.Fprint(w, "data: "+`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"one","type":"function","function":{"name":"read","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`+"\n\n")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()
	client, err := NewClient(Config{APIKey: "test", BaseURL: server.URL, Model: "test"})
	if err != nil {
		t.Fatal(err)
	}
	conv := client.NewConversation()
	conv.AddText("test")
	ctx, cancel := WithStreamTimeouts(context.Background(), 500*time.Millisecond, 90*time.Millisecond, 2*time.Second)
	defer cancel()
	tool := Tool{Name: "read", Parameters: json.RawMessage(`{"type":"object"}`), Run: func(ctx context.Context, _ json.RawMessage) (ToolResult, error) {
		time.Sleep(160 * time.Millisecond)
		return ToolResult{Text: "result"}, ctx.Err()
	}}
	var reply string
	err = conv.SendToolStream(ctx, ToolStreamOptions{Allowed: []string{"read"}, Registry: ToolRegistry{"read": tool}, MaxCalls: 2}, func(s string) error { reply += s; return nil })
	if err != nil || reply != "ok" || !strings.Contains(StreamTimeoutDetails(ctx), "第 2 次") {
		t.Fatalf("reply=%q err=%v details=%s", reply, err, StreamTimeoutDetails(ctx))
	}
	start, first, last := StreamTextTimes(ctx)
	if start.IsZero() || first.Sub(start) < 150*time.Millisecond || first != last {
		t.Fatalf("expected only the final request and its single text frame: %v %v %v", start, first, last)
	}
	time.Sleep(120 * time.Millisecond)
	if ctx.Err() != nil {
		t.Fatalf("timer survived completion: %v", context.Cause(ctx))
	}
}

func TestStreamHeartbeatDiagnostics(t *testing.T) {
	for _, mode := range []string{"heartbeat-only", "after-reasoning", "reasoning-stall", "total", "long-reasoning"} {
		t.Run(mode, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				send := func(data string) { fmt.Fprint(w, data+"\n\n"); w.(http.Flusher).Flush() }
				const reasoning = `data: {"choices":[{"delta":{"reasoning_content":"private-text"}}]}`
				if mode != "heartbeat-only" {
					send(reasoning)
				}
				if mode == "reasoning-stall" {
					<-r.Context().Done()
					return
				}
				ticker := time.NewTicker(30 * time.Millisecond)
				defer ticker.Stop()
				for i := 0; ; i++ {
					select {
					case <-r.Context().Done():
						return
					case <-ticker.C:
					}
					if mode == "long-reasoning" {
						send(reasoning)
					} else {
						send(": keep-alive")
					}
					if i == 8 && (mode == "after-reasoning" || mode == "long-reasoning") {
						send(`data: {"choices":[{"delta":{"content":"reply"}}]}`)
						send("data: [DONE]")
						return
					}
				}
			}))
			defer server.Close()
			client, err := NewClient(Config{APIKey: "test", BaseURL: server.URL, Model: "test"})
			if err != nil {
				t.Fatal(err)
			}
			conv := client.NewConversation()
			conv.AddText("test")
			ctx, cancel := WithStreamTimeouts(context.Background(), 230*time.Millisecond, 150*time.Millisecond, 650*time.Millisecond)
			defer cancel()
			var answer string
			err = conv.SendStream(ctx, func(s string) error { answer += s; return nil })
			details := StreamTimeoutDetails(ctx)
			if strings.Contains(details, "private-text") {
				t.Fatal("leaked reasoning")
			}
			expected := map[string]string{"heartbeat-only": "等待模型首包超时", "reasoning-stall": "未返回数据", "total": "总时长上限"}[mode]
			if expected == "" {
				if err != nil || answer != "reply" {
					t.Fatalf("reply=%q err=%v details=%s", answer, err, details)
				}
				return
			}
			if err == nil || !strings.Contains(fmt.Sprint(context.Cause(ctx)), expected) || !strings.Contains(details, "正文无") {
				t.Fatalf("cause=%v err=%v details=%s", context.Cause(ctx), err, details)
			}
			if mode == "heartbeat-only" && (!strings.Contains(details, "距上次心跳") || !strings.Contains(details, "推理分片无")) {
				t.Fatal(details)
			}
			if mode != "heartbeat-only" && !strings.Contains(details, "距上次有效输出") {
				t.Fatal(details)
			}
		})
	}
}
