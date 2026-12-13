// Command peer is a synthetic ACP v1 peer for client transport tests.
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"sync"
	"time"
)

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
}

type peer struct {
	mode    string
	logPath string
	writeMu sync.Mutex
	logMu   sync.Mutex
}

func main() {
	mode := flag.String("mode", "echo", "echo, stop-reading, permission-exit, or updates")
	logPath := flag.String("log", "", "optional JSONL log path")
	flag.Parse()
	p := &peer{mode: *mode, logPath: *logPath}
	if err := p.run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func (p *peer) run() error {
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 8<<20)
	for scanner.Scan() {
		var msg message
		if err := json.Unmarshal(scanner.Bytes(), &msg); err != nil {
			return err
		}
		switch msg.Method {
		case "initialize":
			p.respond(msg.ID, map[string]any{
				"protocolVersion": 1,
				"agentCapabilities": map[string]any{
					"loadSession":         true,
					"promptCapabilities":  map[string]bool{"image": true},
					"sessionCapabilities": map[string]any{"resume": map[string]any{}},
				},
			})
		case "session/new", "session/resume":
			var raw map[string]json.RawMessage
			_ = json.Unmarshal(msg.Params, &raw)
			p.log(map[string]any{"method": msg.Method, "mcpServersRaw": string(raw["mcpServers"])})
			if p.mode == "stop-reading" && msg.Method == "session/new" {
				p.respond(msg.ID, map[string]string{"sessionId": "sess_main"})
				time.Sleep(10 * time.Minute)
				return nil
			}
			p.respond(msg.ID, map[string]string{"sessionId": "sess_main"})
		case "session/prompt":
			switch p.mode {
			case "ignore-cancel":
				p.update("sess_main", "partial")
			case "permission-exit":
				p.requestPermission()
				time.Sleep(100 * time.Millisecond)
				return nil
			case "updates":
				p.update("sess_other", "wrong session")
				p.update("sess_main", "right session")
				p.respond(msg.ID, map[string]string{"stopReason": "end_turn"})
			default:
				p.update("sess_main", "answer")
				p.respond(msg.ID, map[string]string{"stopReason": "end_turn"})
			}
		case "session/cancel":
			// The client's cancellation path is exercised by chat integration
			// tests; this peer has no in-flight prompt here.
		}
	}
	return scanner.Err()
}

func (p *peer) requestPermission() {
	p.write(map[string]any{
		"jsonrpc": "2.0", "id": 900, "method": "session/request_permission",
		"params": map[string]any{
			"sessionId": "sess_main",
			"toolCall":  map[string]any{"toolCallId": "tool-1", "title": "Synthetic"},
			"options":   []map[string]string{{"optionId": "allow-once", "name": "Allow once", "kind": "allow_once"}},
		},
	})
}

func (p *peer) update(sessionID, text string) {
	p.write(map[string]any{
		"jsonrpc": "2.0", "method": "session/update",
		"params": map[string]any{
			"sessionId": sessionID,
			"update": map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]string{"type": "text", "text": text},
			},
		},
	})
}

func (p *peer) respond(id json.RawMessage, result any) {
	p.write(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func (p *peer) write(value any) {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	data, _ := json.Marshal(value)
	_, _ = os.Stdout.Write(append(data, '\n'))
}

func (p *peer) log(value map[string]any) {
	if p.logPath == "" {
		return
	}
	data, _ := json.Marshal(value)
	p.logMu.Lock()
	defer p.logMu.Unlock()
	file, err := os.OpenFile(p.logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	defer file.Close()
	_, _ = file.Write(append(data, '\n'))
}
