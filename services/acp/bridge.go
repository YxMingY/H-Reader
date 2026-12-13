package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	MCPBridgeArg = "acp-mcp-bridge"

	mcpURLEnv   = "HREADER_MCP_URL"
	mcpTokenEnv = "HREADER_MCP_TOKEN"

	mcpProtocolVersion = "2024-11-05"
)

// IsMCPBridgeArgs reports whether the process was started as the per-session
// read-only PDF MCP server that ACP agents launch.
func IsMCPBridgeArgs(args []string) bool {
	return len(args) > 0 && args[0] == MCPBridgeArg
}

type mcpTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

var pdfMCPTools = []mcpTool{
	{
		Name:        "search_pdf",
		Description: "Search the PDF currently open in H-Reader for an exact phrase. Results include stable source IDs such as S1. Cite the IDs you use.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","minLength":1,"maxLength":200}},"required":["query"],"additionalProperties":false}`),
	},
	{
		Name:        "read_pdf_page",
		Description: "Read one page or half of the PDF currently open in H-Reader. Results include stable source IDs such as S1. Cite the IDs you use.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"page":{"type":"integer","minimum":1},"part":{"type":"string","enum":["full","left","right","top","bottom"]},"offset":{"type":"integer","minimum":0}},"required":["page"],"additionalProperties":false}`),
	},
}

type mcpMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type mcpCallParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type mcpToolResult struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	IsError bool `json:"isError,omitempty"`
}

type mcpHTTPResponse struct {
	Text  string `json:"text"`
	Error string `json:"error"`
}

// RunMCPBridge serves the Model Context Protocol over stdio and forwards tool
// calls to H-Reader's loopback-only, per-turn PDF endpoint.
func RunMCPBridge(ctx context.Context, in io.Reader, out io.Writer) error {
	endpoint := strings.TrimSpace(os.Getenv(mcpURLEnv))
	token := strings.TrimSpace(os.Getenv(mcpTokenEnv))
	if endpoint == "" || token == "" {
		return errors.New("PDF MCP bridge is missing its endpoint or session token")
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Scheme != "http" || parsed.Hostname() != "127.0.0.1" && parsed.Hostname() != "::1" {
		return errors.New("PDF MCP bridge endpoint must be loopback HTTP")
	}
	client := &http.Client{Timeout: 25 * time.Second}
	bridge := &stdioMCPBridge{
		ctx: ctx, in: in, out: out, endpoint: endpoint, token: token, client: client,
	}
	return bridge.run()
}

type stdioMCPBridge struct {
	ctx      context.Context
	in       io.Reader
	out      io.Writer
	endpoint string
	token    string
	client   *http.Client
	writeMu  sync.Mutex
}

func (b *stdioMCPBridge) run() error {
	scanner := bufio.NewScanner(b.in)
	scanner.Buffer(make([]byte, 64*1024), 4<<20)
	for scanner.Scan() {
		line := append([]byte(nil), scanner.Bytes()...)
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var message mcpMessage
		if err := json.Unmarshal(line, &message); err != nil {
			return fmt.Errorf("invalid MCP message: %w", err)
		}
		if b.ctx.Err() != nil {
			return b.ctx.Err()
		}
		if len(message.ID) != 0 && string(message.ID) != "null" {
			b.handleRequest(message)
		}
	}
	return scanner.Err()
}

func (b *stdioMCPBridge) handleRequest(message mcpMessage) {
	switch message.Method {
	case "initialize":
		version := mcpProtocolVersion
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if json.Unmarshal(message.Params, &params) == nil && strings.TrimSpace(params.ProtocolVersion) != "" {
			version = params.ProtocolVersion
		}
		b.writeResult(message.ID, map[string]any{
			"protocolVersion": version,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]string{"name": "hreader-pdf", "version": "1"},
		})
	case "ping":
		b.writeResult(message.ID, map[string]any{})
	case "tools/list":
		b.writeResult(message.ID, map[string]any{"tools": pdfMCPTools})
	case "tools/call":
		b.callTool(message)
	default:
		b.writeError(message.ID, -32601, "method not found")
	}
}

func (b *stdioMCPBridge) callTool(message mcpMessage) {
	var params mcpCallParams
	if err := json.Unmarshal(message.Params, &params); err != nil {
		b.writeToolError(message.ID, "invalid tool arguments")
		return
	}
	allowed := false
	for _, tool := range pdfMCPTools {
		if tool.Name == params.Name {
			allowed = true
			break
		}
	}
	if !allowed {
		b.writeToolError(message.ID, "unknown tool")
		return
	}
	if len(params.Arguments) == 0 || string(params.Arguments) == "null" {
		params.Arguments = json.RawMessage(`{}`)
	}
	text, err := b.callHReader(params.Name, params.Arguments)
	if err != nil {
		b.writeToolError(message.ID, err.Error())
		return
	}
	b.writeResult(message.ID, mcpToolResult{Content: []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}{{Type: "text", Text: text}}})
}

func (b *stdioMCPBridge) callHReader(tool string, arguments json.RawMessage) (string, error) {
	payload, err := json.Marshal(struct {
		Tool      string          `json:"tool"`
		Arguments json.RawMessage `json:"arguments"`
	}{tool, arguments})
	if err != nil {
		return "", err
	}
	request, err := http.NewRequestWithContext(b.ctx, http.MethodPost, b.endpoint, bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+b.token)
	response, err := b.client.Do(request)
	if err != nil {
		return "", fmt.Errorf("PDF tool request failed: %w", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 2<<20))
	if err != nil {
		return "", fmt.Errorf("read PDF tool response: %w", err)
	}
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("PDF tool rejected: %s", strings.TrimSpace(string(body)))
	}
	var result mcpHTTPResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return "", fmt.Errorf("decode PDF tool response: %w", err)
	}
	if result.Error != "" {
		return "", errors.New(result.Error)
	}
	if strings.TrimSpace(result.Text) == "" {
		return "", errors.New("PDF tool returned no content")
	}
	return result.Text, nil
}

func (b *stdioMCPBridge) writeToolError(id json.RawMessage, text string) {
	b.writeResult(id, mcpToolResult{IsError: true, Content: []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}{{Type: "text", Text: text}}})
}

func (b *stdioMCPBridge) writeResult(id json.RawMessage, result any) {
	b.write(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func (b *stdioMCPBridge) writeError(id json.RawMessage, code int, message string) {
	b.write(map[string]any{"jsonrpc": "2.0", "id": id,
		"error": map[string]any{"code": code, "message": message}})
}

func (b *stdioMCPBridge) write(value any) {
	b.writeMu.Lock()
	defer b.writeMu.Unlock()
	data, err := json.Marshal(value)
	if err != nil {
		return
	}
	data = append(data, '\n')
	_, _ = b.out.Write(data)
}
