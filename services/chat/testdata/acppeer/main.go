// Command acppeer is a synthetic ACP v1 peer used by tests. It only handles
// the small subset of ACP and MCP that H-Reader exercises.
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   json.RawMessage `json:"error,omitempty"`
}

type peer struct {
	mode       string
	logPath    string
	writeMu    sync.Mutex
	servers    []mcpServer
	pendingID  json.RawMessage
	pendingLog string
	logMu      sync.Mutex
}

type mcpServer struct {
	Name    string   `json:"name"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
	Env     []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"env"`
}

func main() {
	mode := flag.String("mode", "basic", "basic, cancel, permission, mcp, stall, stall-after-update, exit-after-prompt, or restore-fail")
	logPath := flag.String("log", "", "optional JSONL log path")
	flag.Parse()
	p := &peer{mode: *mode, logPath: *logPath}
	p.log(map[string]any{"event": "start", "pid": os.Getpid()})
	if err := p.run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func (p *peer) run() error {
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 8<<20)
	for scanner.Scan() {
		var message rpcMessage
		if err := json.Unmarshal(scanner.Bytes(), &message); err != nil {
			return err
		}
		if message.Method != "" {
			p.handleRequest(message)
		} else {
			p.handleResponse(message)
		}
	}
	return scanner.Err()
}

func (p *peer) handleRequest(message rpcMessage) {
	switch message.Method {
	case "initialize":
		capabilities := map[string]any{
			"loadSession": true,
			"promptCapabilities": map[string]bool{
				"image": p.mode != "no-images", "audio": false, "embeddedContext": false,
			},
		}
		if p.mode != "load" {
			capabilities["sessionCapabilities"] = map[string]any{"resume": map[string]any{}}
		}
		p.respond(message.ID, map[string]any{
			"protocolVersion":   1,
			"agentInfo":         map[string]string{"name": "synthetic-acp", "title": "Synthetic ACP", "version": "1"},
			"agentCapabilities": capabilities,
		})
	case "session/new":
		if p.mode == "auth-required" {
			p.respondError(message.ID, -32000, "synthetic login required")
			return
		}
		var params struct {
			CWD        string      `json:"cwd"`
			MCPServers []mcpServer `json:"mcpServers"`
		}
		_ = json.Unmarshal(message.Params, &params)
		var raw map[string]json.RawMessage
		_ = json.Unmarshal(message.Params, &raw)
		p.servers = params.MCPServers
		p.log(map[string]any{"event": "session/new", "cwdIsAbsolute": strings.HasPrefix(params.CWD, "/") || len(params.CWD) > 2,
			"mcpServers": params.MCPServers, "mcpServersRaw": string(raw["mcpServers"])})
		p.respond(message.ID, map[string]string{"sessionId": "sess_synthetic"})
	case "session/resume":
		if p.mode == "restore-fail" {
			p.respondError(message.ID, -32002, "synthetic session was not found")
			return
		}
		if p.mode == "restore-transient" {
			os.Exit(1)
		}
		p.respond(message.ID, map[string]any{})
	case "session/load":
		if p.mode == "restore-fail" {
			p.respondError(message.ID, -32002, "synthetic session was not found")
			return
		}
		if p.mode == "load" {
			p.sendUpdateFor("sess_synthetic", "REPLAYED HISTORY")
		}
		p.respond(message.ID, map[string]any{})
	case "session/prompt":
		var params struct {
			SessionID string `json:"sessionId"`
			Prompt    []struct {
				Type     string `json:"type"`
				Text     string `json:"text"`
				MimeType string `json:"mimeType"`
			} `json:"prompt"`
		}
		_ = json.Unmarshal(message.Params, &params)
		var text string
		var images int
		for _, block := range params.Prompt {
			if block.Type == "text" {
				text += block.Text
			}
			if block.Type == "image" {
				images++
			}
		}
		p.log(map[string]any{"event": "prompt", "text": text, "images": images})
		switch p.mode {
		case "cancel":
			p.sendUpdate("partial")
			p.pendingID = append(json.RawMessage(nil), message.ID...)
			p.pendingLog = "cancelled"
		case "stall":
			p.pendingID = append(json.RawMessage(nil), message.ID...)
			p.pendingLog = "stalled"
		case "stall-after-update":
			p.sendUpdate("partial")
			p.pendingID = append(json.RawMessage(nil), message.ID...)
			p.pendingLog = "stalled"
		case "permission":
			p.pendingID = append(json.RawMessage(nil), message.ID...)
			p.request(map[string]any{
				"sessionId": params.SessionID,
				"toolCall":  map[string]any{"toolCallId": "tool-1", "title": "Synthetic tool", "kind": "execute", "status": "pending"},
				"options": []map[string]string{
					{"optionId": "allow-always", "name": "Always allow", "kind": "allow_always"},
					{"optionId": "allow-once", "name": "Allow once", "kind": "allow_once"},
					{"optionId": "reject-once", "name": "Reject", "kind": "reject_once"},
				},
			})
		case "mcp":
			p.runMCP()
			p.sendUpdate("Mock ACP answer [S1]")
			p.respond(message.ID, map[string]string{"stopReason": "end_turn"})
		default:
			p.sendWrongUpdate()
			p.sendUpdate("Mock ACP answer [S1]")
			p.respond(message.ID, map[string]string{"stopReason": "end_turn"})
			if p.mode == "exit-after-prompt" {
				time.Sleep(100 * time.Millisecond)
				os.Exit(0)
			}
		}
	case "session/cancel":
		if len(p.pendingID) > 0 {
			p.log(map[string]any{"event": "cancel"})
			p.respond(p.pendingID, map[string]string{"stopReason": "cancelled"})
			p.pendingID = nil
		}
	}
}

func (p *peer) handleResponse(message rpcMessage) {
	if strings.TrimSpace(string(message.ID)) != "900" {
		return
	}
	var result struct {
		Outcome struct {
			Outcome  string `json:"outcome"`
			OptionID string `json:"optionId"`
		} `json:"outcome"`
	}
	_ = json.Unmarshal(message.Result, &result)
	p.log(map[string]any{"event": "permission", "outcome": result.Outcome.Outcome, "optionId": result.Outcome.OptionID})
	p.sendUpdate("Permission resolved")
	if len(p.pendingID) > 0 {
		p.respond(p.pendingID, map[string]string{"stopReason": "end_turn"})
		p.pendingID = nil
	}
}

func (p *peer) sendUpdate(text string) {
	p.sendUpdateFor("sess_synthetic", text)
}

func (p *peer) sendWrongUpdate() {
	p.sendUpdateFor("sess_other", "WRONG SESSION ANSWER")
}

func (p *peer) sendUpdateFor(sessionID, text string) {
	p.notify("session/update", map[string]any{
		"sessionId": sessionID,
		"update": map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]string{"type": "text", "text": text},
		},
	})
}

func (p *peer) runMCP() {
	if len(p.servers) == 0 {
		p.log(map[string]any{"event": "mcp", "error": "no server"})
		return
	}
	server := p.servers[0]
	cmd := exec.Command(server.Command, server.Args...)
	env := os.Environ()
	for _, item := range server.Env {
		env = append(env, item.Name+"="+item.Value)
	}
	cmd.Env = env
	stdin, err := cmd.StdinPipe()
	if err != nil {
		p.log(map[string]any{"event": "mcp", "error": err.Error()})
		return
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		p.log(map[string]any{"event": "mcp", "error": err.Error()})
		return
	}
	if err := cmd.Start(); err != nil {
		p.log(map[string]any{"event": "mcp", "error": err.Error()})
		return
	}
	defer func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}()
	reader := bufio.NewReader(stdout)
	call := func(id int, method string, params any) map[string]json.RawMessage {
		payload, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
		_, _ = stdin.Write(append(payload, '\n'))
		for {
			line, err := reader.ReadBytes('\n')
			if err != nil {
				p.log(map[string]any{"event": "mcp", "error": err.Error()})
				return nil
			}
			var response map[string]json.RawMessage
			if json.Unmarshal(line, &response) != nil {
				continue
			}
			var got int
			_ = json.Unmarshal(response["id"], &got)
			if got == id {
				return response
			}
		}
	}
	init := call(1, "initialize", map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{}, "clientInfo": map[string]string{"name": "synthetic-acp", "version": "1"}})
	p.log(map[string]any{"event": "mcp", "phase": "initialize", "result": rawString(init["result"])})
	tools := call(2, "tools/list", map[string]any{})
	var toolsResult struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	_ = json.Unmarshal(tools["result"], &toolsResult)
	names := make([]string, 0, len(toolsResult.Tools))
	for _, tool := range toolsResult.Tools {
		names = append(names, tool.Name)
	}
	p.log(map[string]any{"event": "mcp", "phase": "tools", "names": names})
	search := call(3, "tools/call", map[string]any{"name": "search_pdf", "arguments": map[string]any{"query": "alpha"}})
	p.log(map[string]any{"event": "mcp", "phase": "search", "result": rawString(search["result"])})
	read := call(4, "tools/call", map[string]any{"name": "read_pdf_page", "arguments": map[string]any{"page": 1}})
	p.log(map[string]any{"event": "mcp", "phase": "read", "result": rawString(read["result"])})
}

func rawString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	return string(raw)
}

func (p *peer) respond(id json.RawMessage, result any) {
	p.write(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func (p *peer) respondError(id json.RawMessage, code int, message string) {
	p.write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": message}})
}

func (p *peer) request(params any) {
	p.write(map[string]any{"jsonrpc": "2.0", "id": 900, "method": "session/request_permission", "params": params})
}

func (p *peer) notify(method string, params any) {
	p.write(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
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
