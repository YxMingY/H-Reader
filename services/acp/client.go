package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

const defaultMaxLineBytes = 8 << 20

var cancelGrace = 5 * time.Second

var (
	ErrConnectionClosed      = errors.New("外部 Agent 连接已关闭")
	ErrCancelNotAcknowledged = errors.New("外部 Agent 未确认取消")
)

type ProcessError struct {
	Err    error
	Stderr string
}

func (e *ProcessError) Error() string {
	message := "外部 Agent 进程已退出"
	if e.Err != nil {
		message += "：" + e.Err.Error()
	}
	if tail := strings.TrimSpace(e.Stderr); tail != "" {
		message += "（" + truncateText(tail, 800) + "）"
	}
	return message
}

func (e *ProcessError) Unwrap() error { return e.Err }

type Options struct {
	Executable   string
	Args         []string
	Dir          string
	Env          []string
	MaxLineBytes int
	OnUpdate     func(sessionID string, update SessionUpdate)
	OnPermission func(context.Context, PermissionRequest) PermissionOutcome
}

type rpcResult struct {
	Result json.RawMessage
	Err    error
}

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
	Result  json.RawMessage `json:"result"`
	Error   *rpcError       `json:"error"`
}

type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func (e *rpcError) Error() string {
	if e == nil {
		return "Agent 请求失败"
	}
	if e.Message == "" {
		return fmt.Sprintf("Agent 请求失败（错误码 %d）", e.Code)
	}
	return e.Message
}

func (e *rpcError) authRequired() bool {
	return e != nil && e.Code == -32000
}

type Client struct {
	opts Options

	mu      sync.Mutex
	nextID  int64
	pending map[int64]chan rpcResult
	closed  bool
	ctx     context.Context
	cancel  context.CancelFunc

	writeMu sync.Mutex
	stdin   io.WriteCloser

	cmd   *exec.Cmd
	guard processGuard

	onUpdateMu   sync.RWMutex
	onUpdate     func(string, SessionUpdate)
	onPermMu     sync.RWMutex
	onPermission func(context.Context, PermissionRequest) PermissionOutcome

	stderrMu  sync.Mutex
	stderr    string
	done      chan struct{}
	closeOnce sync.Once
}

// Start launches the configured program without a shell and prepares ACP
// message handling. The caller must call Close.
func Start(options Options) (*Client, error) {
	if strings.TrimSpace(options.Executable) == "" {
		return nil, errors.New("请填写外部 Agent 的可执行文件")
	}
	if options.MaxLineBytes <= 0 {
		options.MaxLineBytes = defaultMaxLineBytes
	}
	ctx, cancel := context.WithCancel(context.Background())
	c := &Client{
		opts: options, pending: make(map[int64]chan rpcResult),
		ctx: ctx, cancel: cancel, onUpdate: options.OnUpdate,
		onPermission: options.OnPermission, done: make(chan struct{}),
	}
	c.guard = newProcessGuard()
	cmd := exec.Command(options.Executable, options.Args...)
	cmd.Dir = options.Dir
	cmd.Env = options.Env
	c.guard.configure(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("连接外部 Agent 输入失败：%w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("连接外部 Agent 输出失败：%w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("连接外部 Agent 错误输出失败：%w", err)
	}
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("启动外部 Agent 失败：%w", err)
	}
	c.cmd, c.stdin = cmd, stdin
	if err := c.guard.attach(cmd); err != nil {
		_ = stdin.Close()
		c.guard.kill(cmd)
		_ = cmd.Wait()
		cancel()
		return nil, fmt.Errorf("限制外部 Agent 进程失败：%w", err)
	}
	go c.readStdout(stdout)
	go c.readStderr(stderr)
	go c.wait()
	return c, nil
}

func (c *Client) wait() {
	err := c.cmd.Wait()
	c.stderrMu.Lock()
	stderr := c.stderr
	c.stderrMu.Unlock()
	processErr := &ProcessError{Err: err, Stderr: stderr}
	if err == nil {
		processErr.Err = errors.New("进程结束")
	}
	c.killProcess()
	c.fail(processErr)
}

func (c *Client) readStdout(reader io.Reader) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64*1024), c.opts.MaxLineBytes)
	for scanner.Scan() {
		line := append([]byte(nil), scanner.Bytes()...)
		if len(strings.TrimSpace(string(line))) == 0 {
			continue
		}
		var message rpcMessage
		if err := json.Unmarshal(line, &message); err != nil {
			c.fail(fmt.Errorf("外部 Agent 返回了无法解析的消息：%w", err))
			c.killProcess()
			return
		}
		c.handleMessage(message)
	}
	if err := scanner.Err(); err != nil {
		c.fail(fmt.Errorf("读取外部 Agent 输出失败：%w", err))
	}
	c.killProcess()
}

func (c *Client) readStderr(reader io.Reader) {
	buffer := make([]byte, 4096)
	for {
		n, err := reader.Read(buffer)
		if n > 0 {
			c.stderrMu.Lock()
			c.stderr += string(buffer[:n])
			if len(c.stderr) > 16*1024 {
				c.stderr = c.stderr[len(c.stderr)-16*1024:]
			}
			c.stderrMu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

func (c *Client) handleMessage(message rpcMessage) {
	if message.Method != "" {
		if len(message.ID) != 0 && string(message.ID) != "null" {
			c.handleRequest(message)
			return
		}
		if message.Method == "session/update" {
			var params SessionNotification
			if err := json.Unmarshal(message.Params, &params); err != nil {
				return
			}
			c.onUpdateMu.RLock()
			handler := c.onUpdate
			c.onUpdateMu.RUnlock()
			if handler != nil {
				handler(params.SessionID, params.Update)
			}
		}
		return
	}
	id, ok := decodeID(message.ID)
	if !ok {
		return
	}
	c.mu.Lock()
	channel := c.pending[id]
	delete(c.pending, id)
	c.mu.Unlock()
	if channel == nil {
		return
	}
	result := rpcResult{Result: message.Result}
	if message.Error != nil {
		result.Err = message.Error
	}
	select {
	case channel <- result:
	default:
	}
}

func (c *Client) handleRequest(message rpcMessage) {
	switch message.Method {
	case "session/request_permission":
		var request PermissionRequest
		if err := json.Unmarshal(message.Params, &request); err != nil {
			c.writeError(message.ID, -32602, "invalid permission request")
			return
		}
		go func() {
			c.onPermMu.RLock()
			handler := c.onPermission
			c.onPermMu.RUnlock()
			outcome := CancelledPermission()
			if handler != nil {
				outcome = handler(c.ctx, request)
			}
			c.writeResult(message.ID, struct {
				Outcome PermissionOutcome `json:"outcome"`
			}{outcome})
		}()
	default:
		// H-Reader advertises no filesystem, terminal, or elicitation
		// capabilities. Reject unexpected requests rather than exposing the
		// host environment.
		c.writeError(message.ID, -32601, "method not supported by H-Reader")
	}
}

func (c *Client) writeError(id json.RawMessage, code int, message string) {
	c.writeResponse(struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Error   *rpcError       `json:"error"`
	}{"2.0", id, &rpcError{Code: code, Message: message}})
}

func (c *Client) writeResult(id json.RawMessage, result any) {
	c.writeResponse(struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Result  any             `json:"result"`
	}{"2.0", id, result})
}

// writeResponse answers an Agent-initiated request with a bounded write. A
// child that stops reading must not wedge the read loop.
func (c *Client) writeResponse(value any) {
	ctx, cancel := context.WithTimeout(c.ctx, 5*time.Second)
	defer cancel()
	_ = c.writeContext(ctx, value)
}

func (c *Client) write(value any) error {
	return c.writeContext(c.ctx, value)
}

// writeContext bounds each stdio write. If the child stops reading, the write
// is abandoned and the whole process is terminated so framing cannot continue
// with a partially written message.
func (c *Client) writeContext(ctx context.Context, value any) error {
	if ctx == nil {
		ctx = c.ctx
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.stdin == nil {
		return ErrConnectionClosed
	}
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	written := make(chan error, 1)
	go func() {
		_, err := c.stdin.Write(data)
		written <- err
	}()
	select {
	case err := <-written:
		if err != nil {
			return fmt.Errorf("%w: %w", ErrConnectionClosed, err)
		}
		return nil
	case <-ctx.Done():
		c.killProcess()
		c.fail(ctx.Err())
		return ctx.Err()
	case <-c.done:
		return ErrConnectionClosed
	}
}

func (c *Client) startRequest(ctx context.Context, method string, params any) (int64, chan rpcResult, error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return 0, nil, ErrConnectionClosed
	}
	c.nextID++
	id := c.nextID
	channel := make(chan rpcResult, 1)
	c.pending[id] = channel
	c.mu.Unlock()

	payload := struct {
		JSONRPC string `json:"jsonrpc"`
		ID      int64  `json:"id"`
		Method  string `json:"method"`
		Params  any    `json:"params,omitempty"`
	}{"2.0", id, method, params}
	if err := c.writeContext(ctx, payload); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return 0, nil, err
	}
	return id, channel, nil
}

func (c *Client) call(ctx context.Context, method string, params any, out any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	id, channel, err := c.startRequest(ctx, method, params)
	if err != nil {
		return err
	}
	select {
	case result := <-channel:
		if result.Err != nil {
			return result.Err
		}
		if out != nil && len(result.Result) > 0 {
			if err := json.Unmarshal(result.Result, out); err != nil {
				return fmt.Errorf("解析外部 Agent 响应失败：%w", err)
			}
		}
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return ctx.Err()
	case <-c.done:
		return ErrConnectionClosed
	}
}

// Initialize negotiates ACP v1 capabilities.
func (c *Client) Initialize(ctx context.Context) (InitializeResult, error) {
	var result InitializeResult
	err := c.call(ctx, "initialize", InitializeRequest{
		ProtocolVersion: ProtocolVersion,
		ClientCapabilities: ClientCapabilities{
			FS:       FileSystemCapabilities{ReadTextFile: false, WriteTextFile: false},
			Terminal: false,
		},
		ClientInfo: &ImplementationInfo{Name: "hreader", Title: "H-Reader", Version: "1"},
	}, &result)
	if err != nil {
		return result, fmt.Errorf("初始化外部 Agent 失败：%w", err)
	}
	if result.ProtocolVersion != ProtocolVersion {
		return result, fmt.Errorf("外部 Agent 使用不兼容的 ACP 协议版本 %d", result.ProtocolVersion)
	}
	return result, nil
}

func (c *Client) NewSession(ctx context.Context, cwd string, servers []MCPServer) (string, error) {
	if servers == nil {
		servers = []MCPServer{}
	}
	var result NewSessionResult
	if err := c.call(ctx, "session/new", NewSessionRequest{CWD: cwd, MCPServers: servers}, &result); err != nil {
		return "", agentSessionError("创建", err)
	}
	if strings.TrimSpace(result.SessionID) == "" {
		return "", errors.New("外部 Agent 没有返回会话 ID")
	}
	return result.SessionID, nil
}

func (c *Client) ResumeSession(ctx context.Context, sessionID, cwd string, servers []MCPServer) error {
	if servers == nil {
		servers = []MCPServer{}
	}
	return c.call(ctx, "session/resume", ResumeSessionRequest{SessionID: sessionID, CWD: cwd, MCPServers: servers}, nil)
}

func (c *Client) LoadSession(ctx context.Context, sessionID, cwd string, servers []MCPServer) error {
	if servers == nil {
		servers = []MCPServer{}
	}
	return c.call(ctx, "session/load", LoadSessionRequest{SessionID: sessionID, CWD: cwd, MCPServers: servers}, nil)
}

func (c *Client) CloseSession(ctx context.Context, sessionID string) error {
	return c.call(ctx, "session/close", struct {
		SessionID string `json:"sessionId"`
	}{sessionID}, nil)
}

func (c *Client) Notify(method string, params any) error {
	ctx, cancel := context.WithTimeout(c.ctx, 5*time.Second)
	defer cancel()
	return c.NotifyContext(ctx, method, params)
}

func (c *Client) NotifyContext(ctx context.Context, method string, params any) error {
	return c.writeContext(ctx, struct {
		JSONRPC string `json:"jsonrpc"`
		Method  string `json:"method"`
		Params  any    `json:"params,omitempty"`
	}{"2.0", method, params})
}

func (c *Client) Cancel(sessionID string) {
	ctx, cancel := context.WithTimeout(c.ctx, 2*time.Second)
	defer cancel()
	_ = c.NotifyContext(ctx, "session/cancel", CancelNotification{SessionID: sessionID})
}

// Prompt starts one turn. On cancellation it notifies the Agent and waits a
// bounded grace period for the cancelled response so the next turn is clean.
func (c *Client) Prompt(ctx context.Context, sessionID string, blocks []ContentBlock) (PromptResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if blocks == nil {
		blocks = []ContentBlock{}
	}
	id, channel, err := c.startRequest(ctx, "session/prompt", PromptRequest{SessionID: sessionID, Prompt: blocks})
	if err != nil {
		return PromptResult{}, err
	}
	select {
	case result := <-channel:
		return decodePromptResult(result)
	case <-ctx.Done():
		c.Cancel(sessionID)
		timer := time.NewTimer(cancelGrace)
		defer timer.Stop()
		select {
		case result := <-channel:
			if result.Err != nil {
				return PromptResult{}, ctx.Err()
			}
			return decodePromptResult(result)
		case <-timer.C:
			c.mu.Lock()
			delete(c.pending, id)
			c.mu.Unlock()
			return PromptResult{}, fmt.Errorf("%w: %w", ctx.Err(), ErrCancelNotAcknowledged)
		case <-c.done:
			return PromptResult{}, fmt.Errorf("%w: %w", ctx.Err(), ErrCancelNotAcknowledged)
		}
	case <-c.done:
		return PromptResult{}, ErrConnectionClosed
	}
}

func decodePromptResult(result rpcResult) (PromptResult, error) {
	if result.Err != nil {
		return PromptResult{}, result.Err
	}
	var prompt PromptResult
	if len(result.Result) > 0 {
		if err := json.Unmarshal(result.Result, &prompt); err != nil {
			return prompt, fmt.Errorf("解析外部 Agent 回答失败：%w", err)
		}
	}
	return prompt, nil
}

func agentSessionError(action string, err error) error {
	var rpc *rpcError
	if errors.As(err, &rpc) && rpc.authRequired() {
		return fmt.Errorf("%s外部 Agent 会话需要登录，请先在该 Agent 中完成登录：%w", action, err)
	}
	return fmt.Errorf("%s外部 Agent 会话失败：%w", action, err)
}

// IsSessionNotFound reports the ACP unknown-session error. Only this explicit
// response is treated as an irreversible restore failure; process, timeout and
// cancellation errors remain retryable.
func IsSessionNotFound(err error) bool {
	var rpc *rpcError
	return errors.As(err, &rpc) && rpc.Code == -32002
}

func (c *Client) SetUpdateHandler(handler func(string, SessionUpdate)) {
	c.onUpdateMu.Lock()
	c.onUpdate = handler
	c.onUpdateMu.Unlock()
}

func (c *Client) SetPermissionHandler(handler func(context.Context, PermissionRequest) PermissionOutcome) {
	c.onPermMu.Lock()
	c.onPermission = handler
	c.onPermMu.Unlock()
}

// Close stops the child process and fails outstanding requests.
func (c *Client) Close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	cancel := c.cancel
	c.mu.Unlock()
	cancel()
	if c.stdin != nil {
		_ = c.stdin.Close()
	}
	c.killProcess()
	select {
	case <-c.done:
	case <-time.After(3 * time.Second):
	}
	c.fail(ErrConnectionClosed)
}

// Closed reports whether the underlying process/connection is no longer usable.
func (c *Client) Closed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

func (c *Client) killProcess() {
	if c.cmd == nil || c.cmd.Process == nil {
		return
	}
	c.guard.kill(c.cmd)
}

func (c *Client) fail(err error) {
	c.mu.Lock()
	if !c.closed {
		c.closed = true
	}
	pending := c.pending
	c.pending = make(map[int64]chan rpcResult)
	c.mu.Unlock()
	c.cancel()
	c.closeOnce.Do(func() { close(c.done) })
	for _, channel := range pending {
		select {
		case channel <- rpcResult{Err: err}:
		default:
		}
	}
}

func decodeID(raw json.RawMessage) (int64, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, false
	}
	var number int64
	if err := json.Unmarshal(raw, &number); err == nil {
		return number, true
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		parsed, parseErr := strconv.ParseInt(text, 10, 64)
		return parsed, parseErr == nil
	}
	return 0, false
}

func truncateText(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}
