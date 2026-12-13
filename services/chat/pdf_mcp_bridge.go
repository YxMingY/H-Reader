package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	pdfMCPMaxCalls     = 12
	pdfMCPCallTimeout  = 20 * time.Second
	pdfMCPMaxBodyBytes = 64 << 10
	pdfMCPPath         = "/acp/mcp/call"
	pdfMCPToolSearch   = "search_pdf"
	pdfMCPToolReadPage = "read_pdf_page"
)

type pdfMCPBridge struct {
	mu       sync.Mutex
	listener net.Listener
	server   *http.Server
	url      string
	turns    map[string]*pdfMCPTurn
	callSeq  uint64
}

type pdfMCPTurn struct {
	scopeType  string
	bookHash   string
	bookPath   string
	sessionID  string
	requestID  string
	documentID string
	expires    time.Time
	tools      bool
	locations  *pdfLocations
	sources    []PDFSource
	calls      int
}

type pdfMCPCall struct {
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
}

type pdfMCPResponse struct {
	Text  string `json:"text,omitempty"`
	Error string `json:"error,omitempty"`
}

func (c *ChatService) ensurePDFMCPBridge() (string, error) {
	c.acpBridgeMu.Lock()
	defer c.acpBridgeMu.Unlock()
	if c.acpBridge != nil {
		return c.acpBridge.url, nil
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("启动 PDF 工具桥失败：%w", err)
	}
	bridge := &pdfMCPBridge{
		listener: listener, url: "http://" + listener.Addr().String() + pdfMCPPath,
		turns: make(map[string]*pdfMCPTurn),
	}
	server := &http.Server{
		Handler:           http.HandlerFunc(c.handlePDFMCPCall),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       30 * time.Second,
	}
	bridge.server = server
	c.acpBridge = bridge
	go func() {
		_ = server.Serve(listener)
	}()
	return bridge.url, nil
}

func (c *ChatService) shutdownPDFMCPBridge() {
	c.acpBridgeMu.Lock()
	bridge := c.acpBridge
	c.acpBridge = nil
	c.acpBridgeMu.Unlock()
	if bridge == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = bridge.server.Shutdown(ctx)
	_ = bridge.listener.Close()
}

func (c *ChatService) registerPDFBridgeSession(token string, scope *chatScopeMeta, sessionID string) {
	c.acpBridgeMu.Lock()
	defer c.acpBridgeMu.Unlock()
	if c.acpBridge == nil {
		return
	}
	c.acpBridge.mu.Lock()
	defer c.acpBridge.mu.Unlock()
	c.acpBridge.turns[token] = &pdfMCPTurn{
		scopeType: scope.ScopeType, bookHash: scope.BookHash,
		bookPath: scope.BookPath, sessionID: sessionID,
	}
}

func (c *ChatService) removePDFBridgeSession(token string) {
	if token == "" {
		return
	}
	c.acpBridgeMu.Lock()
	bridge := c.acpBridge
	c.acpBridgeMu.Unlock()
	if bridge == nil {
		return
	}
	bridge.mu.Lock()
	delete(bridge.turns, token)
	bridge.mu.Unlock()
}

func (c *ChatService) beginPDFTurn(token, requestID string, scope *chatScopeMeta, sessionID string, request *PDFQuestion) {
	c.acpBridgeMu.Lock()
	bridge := c.acpBridge
	c.acpBridgeMu.Unlock()
	if bridge == nil || token == "" {
		return
	}
	bridge.mu.Lock()
	defer bridge.mu.Unlock()
	turn := bridge.turns[token]
	if turn == nil {
		turn = &pdfMCPTurn{scopeType: scope.ScopeType}
		bridge.turns[token] = turn
	}
	turn.bookHash, turn.bookPath = scope.BookHash, scope.BookPath
	turn.sessionID, turn.requestID = sessionID, requestID
	turn.documentID, turn.tools = request.DocumentID, request.Tools
	turn.expires = time.Now().Add(acpTotalTimeout + acpIdleTimeout)
	turn.locations = newPDFLocations(request.DocumentID)
	turn.sources = nil
	turn.calls = 0
	if anchors := request.selectionAnchors(); len(anchors) > 0 {
		var selected []PDFSource
		for _, anchor := range anchors {
			for _, region := range anchor.Regions {
				selected = append(selected, PDFSource{
					SourceType: "selection", PDFRegion: region, Text: anchor.Quote,
				})
			}
		}
		if len(selected) > 64 {
			selected = selected[:64]
		}
		_, sources := turn.locations.addSources(selected, 0, pdfSourceCharacterLimit)
		turn.sources = sources
	}
}

func (c *ChatService) finishPDFTurn(token, requestID string) []PDFSource {
	c.acpBridgeMu.Lock()
	bridge := c.acpBridge
	c.acpBridgeMu.Unlock()
	if bridge == nil || token == "" {
		return nil
	}
	bridge.mu.Lock()
	turn := bridge.turns[token]
	if turn == nil || turn.requestID != requestID {
		bridge.mu.Unlock()
		return nil
	}
	sources := append([]PDFSource{}, turn.sources...)
	turn.requestID = ""
	turn.tools = false
	bridge.mu.Unlock()
	c.cancelPendingPDFCalls(requestID)
	return sources
}

// cancelPendingPDFCalls releases frontend PDF work that belongs to a finished
// or cancelled turn so the MCP bridge never waits for an abandoned answer.
func (c *ChatService) cancelPendingPDFCalls(requestID string) {
	c.pdfCalls.Range(func(key, value any) bool {
		pair, ok := key.([2]string)
		if !ok || pair[0] != requestID {
			return true
		}
		if !c.pdfCalls.CompareAndDelete(key, value) {
			return true
		}
		pending := value.(*pdfPendingCall)
		select {
		case pending.result <- PDFToolResult{
			RequestID: requestID, CallID: pair[1], DocumentID: pending.documentID,
			Error: "PDF tool request was cancelled",
		}:
		default:
		}
		return true
	})
}

func (c *ChatService) handlePDFMCPCall(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != pdfMCPPath {
		http.NotFound(w, r)
		return
	}
	token, ok := bearerToken(r.Header.Get("Authorization"))
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	c.acpBridgeMu.Lock()
	bridge := c.acpBridge
	c.acpBridgeMu.Unlock()
	if bridge == nil {
		http.Error(w, "PDF tools are unavailable", http.StatusServiceUnavailable)
		return
	}
	bridge.mu.Lock()
	_, known := bridge.turns[token]
	bridge.mu.Unlock()
	if !known {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, pdfMCPMaxBodyBytes+1))
	if err != nil || len(body) > pdfMCPMaxBodyBytes {
		http.Error(w, "invalid PDF tool request", http.StatusBadRequest)
		return
	}
	var call pdfMCPCall
	if err := json.Unmarshal(body, &call); err != nil || call.Tool == "" {
		http.Error(w, "invalid PDF tool request", http.StatusBadRequest)
		return
	}
	if call.Tool != pdfMCPToolSearch && call.Tool != pdfMCPToolReadPage {
		http.Error(w, "tool not available", http.StatusForbidden)
		return
	}
	if len(call.Arguments) == 0 || string(call.Arguments) == "null" {
		call.Arguments = json.RawMessage(`{}`)
	}
	if len(call.Arguments) > 2048 {
		writePDFMCPResponse(w, pdfMCPResponse{Error: "PDF tool arguments are too large"})
		return
	}
	text, err := c.runPDFMCPTool(r.Context(), bridge, token, call.Tool, call.Arguments)
	if err != nil {
		writePDFMCPResponse(w, pdfMCPResponse{Error: err.Error()})
		return
	}
	writePDFMCPResponse(w, pdfMCPResponse{Text: text})
}

func bearerToken(header string) (string, bool) {
	token, ok := strings.CutPrefix(header, "Bearer ")
	if !ok || token == "" {
		return "", false
	}
	return token, true
}

func writePDFMCPResponse(w http.ResponseWriter, response pdfMCPResponse) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(response)
}

func (c *ChatService) runPDFMCPTool(ctx context.Context, bridge *pdfMCPBridge, token, tool string, args json.RawMessage) (string, error) {
	bridge.mu.Lock()
	turn := bridge.turns[token]
	if turn == nil {
		bridge.mu.Unlock()
		return "", errors.New("PDF tool session is no longer active")
	}
	if turn.requestID == "" || !turn.tools {
		bridge.mu.Unlock()
		return "", errors.New("PDF tools are disabled for this turn")
	}
	if time.Now().After(turn.expires) {
		bridge.mu.Unlock()
		return "", errors.New("PDF tool session expired")
	}
	if turn.calls >= pdfMCPMaxCalls {
		bridge.mu.Unlock()
		return "", errors.New("PDF tool call limit reached")
	}
	turn.calls++
	requestID, documentID := turn.requestID, turn.documentID
	bridge.callSeq++
	callID := fmt.Sprintf("acp_%d", bridge.callSeq)
	bridge.mu.Unlock()

	pending := &pdfPendingCall{documentID: documentID, result: make(chan PDFToolResult, 1)}
	key := [2]string{requestID, callID}
	c.pdfCalls.Store(key, pending)
	defer c.pdfCalls.Delete(key)
	if c.emit("chat_pdf_tool_request:"+requestID, map[string]any{
		"requestId": requestID, "callId": callID, "documentId": documentID,
		"name": tool, "args": args,
	}) {
		return "", errors.New("PDF tool request was cancelled")
	}
	timer := time.NewTimer(pdfMCPCallTimeout)
	defer timer.Stop()
	select {
	case result := <-pending.result:
		if result.Error != "" {
			return "", fmt.Errorf("PDF read failed: %s", result.Error)
		}
		if result.DocumentID != documentID {
			return "", errors.New("PDF tool returned a different document")
		}
		if tool == pdfMCPToolSearch {
			for i := range result.Sources {
				result.Sources[i].SourceType = "search"
			}
		}
		bridge.mu.Lock()
		if bridge.turns[token] != turn || turn.requestID != requestID {
			bridge.mu.Unlock()
			return "", errors.New("PDF tool request is no longer active")
		}
		remaining := 64 - len(turn.sources)
		if remaining <= 0 {
			bridge.mu.Unlock()
			return "PDF source inventory limit reached; no new source IDs were assigned.", nil
		}
		incoming := result.Sources
		if len(incoming) > remaining {
			incoming = incoming[:remaining]
		}
		text, added := turn.locations.addSources(incoming, len(turn.sources), pdfSourceCharacterLimit)
		turn.sources = append(turn.sources, added...)
		bridge.mu.Unlock()
		if text == "" {
			return "No matching PDF evidence.", nil
		}
		return "PDF tool result. Cite source IDs such as [S1] when using this evidence.\n" + text, nil
	case <-ctx.Done():
		return "", ctx.Err()
	case <-timer.C:
		return "", errors.New("PDF read timed out")
	}
}
