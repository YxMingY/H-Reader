package chat

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"hreader/services/acp"
	"hreader/services/acp/registry"
	"hreader/services/config"
)

const (
	acpSetupTimeout   = 60 * time.Second
	acpFirstTimeout   = 3 * time.Minute
	acpIdleTimeout    = 90 * time.Second
	acpTotalTimeout   = 10 * time.Minute
	acpConnectionIdle = 30 * time.Minute
	acpMaxConnections = 8
)

// acpPromptTimeouts holds the first-response and idle limits for one prompt.
// Zero values fall back to the package defaults; tests set shorter limits.
type acpPromptTimeouts struct {
	firstResponse time.Duration
	idle          time.Duration
}

func (t acpPromptTimeouts) resolved() acpPromptTimeouts {
	if t.firstResponse <= 0 {
		t.firstResponse = acpFirstTimeout
	}
	if t.idle <= 0 {
		t.idle = acpIdleTimeout
	}
	return t
}

var (
	errACPSessionRestore = errors.New("无法恢复外部 Agent 会话")
	errACPClosed         = errors.New("外部 Agent 服务已关闭")
)

type acpChatConnection struct {
	Key          string
	ProfileID    string
	Client       *acp.Client
	SessionID    string
	Capabilities acp.AgentCapabilities
	BridgeToken  string
	WorkDir      string
	CreatedAt    time.Time
	LastUsed     time.Time
	Active       bool
}

type acpPermissionChoice struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
}

type acpPermissionPayload struct {
	RequestID    string                `json:"requestId"`
	PermissionID string                `json:"permissionId"`
	Title        string                `json:"title"`
	Kind         string                `json:"kind"`
	ToolCallID   string                `json:"toolCallId,omitempty"`
	Options      []acpPermissionChoice `json:"options"`
}

type acpPendingPermission struct {
	requestID string
	choices   map[string]acp.PermissionOption
	result    chan acp.PermissionOutcome
}

func acpSessionKey(scope *chatScopeMeta, sessionID string) string {
	// Keep the old logical path as the work directory seed so previously
	// stored ACP sessions continue to resolve after SQLite migration.
	configDir, _ := os.UserConfigDir()
	root := filepath.Join(configDir, "hreader", "chat_store", "scopes")
	if scope.ScopeType == chatScopeBook {
		return filepath.Join(root, "books", scope.BookHash, "sessions", sessionID+".json")
	}
	return filepath.Join(root, "library", "sessions", sessionID+".json")
}

func acpToken() string {
	return rand.Text()
}

func acpWorkingDirectory(key string) (string, error) {
	base, err := os.UserCacheDir()
	if err != nil || strings.TrimSpace(base) == "" {
		base = os.TempDir()
	}
	digest := sha256.Sum256([]byte(key))
	dir := filepath.Join(base, "hreader", "acp-workspaces", hex.EncodeToString(digest[:12]))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("创建外部 Agent 工作目录失败：%w", err)
	}
	return dir, nil
}

func (c *ChatService) acpWorkingDirectoryForTest() (string, error) {
	return acpWorkingDirectory("test-" + acpToken())
}

// acpEnvironment passes only the user environment needed by local agents to
// find their installation and existing login. Credentials and unrelated
// configuration from H-Reader are not inherited.
func acpEnvironment() []string {
	allowed := map[string]bool{
		"PATH": true, "PATHEXT": true, "SYSTEMROOT": true, "SYSTEMDRIVE": true,
		"COMSPEC": true, "WINDIR": true, "TEMP": true, "TMP": true, "TMPDIR": true,
		"HOME": true, "USERPROFILE": true, "HOMEDRIVE": true, "HOMEPATH": true,
		"APPDATA": true, "LOCALAPPDATA": true, "PROGRAMDATA": true,
		"XDG_CONFIG_HOME": true, "XDG_DATA_HOME": true, "XDG_CACHE_HOME": true,
		"LANG": true, "LC_ALL": true, "LC_CTYPE": true, "TZ": true,
		"SHELL": true, "USER": true, "LOGNAME": true, "TERM": true,
		"CODEX_HOME": true, "NO_COLOR": true,
	}
	var env []string
	for _, entry := range os.Environ() {
		name, _, ok := strings.Cut(entry, "=")
		if !ok || !allowed[strings.ToUpper(name)] {
			continue
		}
		upper := strings.ToUpper(name)
		if strings.Contains(upper, "KEY") || strings.Contains(upper, "TOKEN") ||
			strings.Contains(upper, "SECRET") || strings.Contains(upper, "PASSWORD") {
			continue
		}
		env = append(env, entry)
	}
	return env
}

// acpRegistryStore returns the shared registry store, creating the default
// application-managed store on first use.
func (c *ChatService) acpRegistryStore() (*registry.Store, error) {
	c.acpRegistryMu.Lock()
	defer c.acpRegistryMu.Unlock()
	if c.acpRegistry != nil {
		return c.acpRegistry, nil
	}
	store, err := registry.DefaultStore()
	if err != nil {
		return nil, err
	}
	c.acpRegistry = store
	return store, nil
}

type acpLaunchSpec struct {
	Executable string
	Args       []string
	Env        map[string]string
}

// resolveACPAgentLaunch turns a saved agent configuration into one verified
// launch command. Registry installs and custom/local commands share this path
// for both connection tests and chat sessions.
func (c *ChatService) resolveACPAgentLaunch(agent config.ACPAgentConfig) (acpLaunchSpec, error) {
	switch agent.AgentSource() {
	case config.ACPAgentSourceRegistry:
		store, err := c.acpRegistryStore()
		if err != nil {
			return acpLaunchSpec{}, err
		}
		if strings.TrimSpace(agent.RegistryID) == "" || strings.TrimSpace(agent.Version) == "" {
			return acpLaunchSpec{}, errors.New("目录安装的 Agent 缺少安装记录，请在设置中重新安装")
		}
		installed, err := store.Resolve(agent.RegistryID, agent.Version)
		if err != nil {
			if errors.Is(err, registry.ErrNotInstalled) {
				return acpLaunchSpec{}, errors.New("此外部 Agent 的安装文件缺失，请在设置中重新安装或移除")
			}
			return acpLaunchSpec{}, err
		}
		return acpLaunchSpec{
			Executable: installed.Executable, Args: append([]string{}, installed.Args...),
			Env: installed.Env,
		}, nil
	case config.ACPAgentSourceCustom, config.ACPAgentSourceLocal:
		if strings.TrimSpace(agent.Executable) == "" {
			return acpLaunchSpec{}, errors.New("此外部 Agent 缺少可执行文件，请在设置中重新填写")
		}
		return acpLaunchSpec{Executable: agent.Executable, Args: append([]string{}, agent.Args...)}, nil
	default:
		return acpLaunchSpec{}, errors.New("此外部 Agent 的来源无效，请在设置中重新添加")
	}
}

func acpOptionsForLaunch(launch acpLaunchSpec, workDir string) acp.Options {
	return acp.Options{
		Executable: launch.Executable, Args: append([]string{}, launch.Args...),
		Dir: workDir, Env: mergeACPEnvironment(acpEnvironment(), launch.Env),
	}
}

// mergeACPEnvironment adds distribution-specific variables to the allowlisted
// user environment. Existing names are replaced case-insensitively and the
// result is sorted for deterministic child environments.
func mergeACPEnvironment(base []string, extra map[string]string) []string {
	if len(extra) == 0 {
		return base
	}
	result := append([]string{}, base...)
	indexByName := make(map[string]int, len(result))
	for index, entry := range result {
		name, _, _ := strings.Cut(entry, "=")
		indexByName[strings.ToUpper(name)] = index
	}
	keys := make([]string, 0, len(extra))
	for key := range extra {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		name := strings.ToUpper(key)
		entry := key + "=" + extra[key]
		if index, ok := indexByName[name]; ok {
			result[index] = entry
		} else {
			indexByName[name] = len(result)
			result = append(result, entry)
		}
	}
	return result
}

func (c *ChatService) ensureACPBridgeCommand() (string, []string, error) {
	if c.acpBridgeCmd != "" {
		return c.acpBridgeCmd, append([]string{}, c.acpBridgeArgs...), nil
	}
	executable, err := os.Executable()
	if err != nil {
		return "", nil, fmt.Errorf("定位 H-Reader 可执行文件失败：%w", err)
	}
	return executable, []string{acp.MCPBridgeArg}, nil
}

func (c *ChatService) acpMCPServersLocked(scope *chatScopeMeta, sessionID, token string) ([]acp.MCPServer, error) {
	if scope.ScopeType != chatScopeBook {
		return nil, nil
	}
	url, err := c.ensurePDFMCPBridge()
	if err != nil {
		return nil, err
	}
	c.registerPDFBridgeSession(token, scope, sessionID)
	command, args, err := c.ensureACPBridgeCommand()
	if err != nil {
		return nil, err
	}
	return []acp.MCPServer{{
		Name: "hreader_pdf", Command: command, Args: args,
		Env: []acp.MCPEnvVariable{
			{Name: "HREADER_MCP_URL", Value: url},
			{Name: "HREADER_MCP_TOKEN", Value: token},
		},
	}}, nil
}

func (c *ChatService) startACPReaper() {
	c.acpMu.Lock()
	closed := c.acpClosed
	c.acpMu.Unlock()
	if closed {
		return
	}
	c.acpReaperMu.Lock()
	defer c.acpReaperMu.Unlock()
	if c.acpReaperStop != nil {
		return
	}
	stop := make(chan struct{})
	c.acpReaperStop = stop
	go func() {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case now := <-ticker.C:
				c.pruneACPConnectionsLocked(now)
			case <-stop:
				return
			}
		}
	}()
}

func (c *ChatService) stopACPReaper() {
	c.acpReaperMu.Lock()
	stop := c.acpReaperStop
	c.acpReaperStop = nil
	c.acpReaperMu.Unlock()
	if stop != nil {
		close(stop)
	}
}

func (c *ChatService) pruneACPConnectionsLocked(now time.Time) {
	c.acpMu.Lock()
	defer c.acpMu.Unlock()
	if c.acpConnections == nil {
		return
	}
	var oldestKey string
	var oldest time.Time
	for key, connection := range c.acpConnections {
		if connection.Active {
			continue
		}
		if now.Sub(connection.LastUsed) > acpConnectionIdle {
			connection.Client.Close()
			delete(c.acpConnections, key)
			c.removePDFBridgeSession(connection.BridgeToken)
			continue
		}
		if oldestKey == "" || connection.LastUsed.Before(oldest) {
			oldestKey, oldest = key, connection.LastUsed
		}
	}
	if len(c.acpConnections) >= acpMaxConnections && oldestKey != "" {
		if connection := c.acpConnections[oldestKey]; connection != nil {
			connection.Client.Close()
			delete(c.acpConnections, oldestKey)
			c.removePDFBridgeSession(connection.BridgeToken)
		}
	}
}

func (c *ChatService) touchACPConnection(connection *acpChatConnection) {
	c.acpMu.Lock()
	if c.acpConnections[connection.Key] == connection {
		connection.LastUsed = time.Now()
	}
	c.acpMu.Unlock()
}

func (c *ChatService) setACPTurnActive(connection *acpChatConnection, active bool) {
	c.acpMu.Lock()
	if c.acpConnections[connection.Key] == connection {
		connection.Active = active
		connection.LastUsed = time.Now()
	}
	c.acpMu.Unlock()
}

func (c *ChatService) retireACPConnection(connection *acpChatConnection) {
	c.acpMu.Lock()
	if c.acpConnections[connection.Key] == connection {
		delete(c.acpConnections, connection.Key)
	}
	connection.Active = false
	c.acpMu.Unlock()
	connection.Client.Close()
	c.removePDFBridgeSession(connection.BridgeToken)
}

func (c *ChatService) ensureACPConnectionLocked(ctx context.Context, scope *chatScopeMeta, stored *storedChatSession, tools bool) (*acpChatConnection, error) {
	if stored.ACPRestoreFailed && stored.ACPSessionID == "" {
		return nil, fmt.Errorf("%w，历史记录已保留；请开始新会话", errACPSessionRestore)
	}
	now := time.Now()
	c.acpMu.Lock()
	if c.acpClosed {
		c.acpMu.Unlock()
		return nil, errACPClosed
	}
	c.acpMu.Unlock()
	c.pruneACPConnectionsLocked(now)
	if c.config == nil {
		return nil, errors.New("外部 Agent 配置尚未加载")
	}
	key := acpSessionKey(scope, stored.SessionID)
	c.acpMu.Lock()
	connection := c.acpConnections[key]
	c.acpMu.Unlock()
	// Keep an already started process usable even after its settings entry was
	// removed or updated. New sessions always resolve the current record.
	if connection != nil && connection.ProfileID == stored.AgentProfileID &&
		(stored.ACPSessionID == "" || connection.SessionID == stored.ACPSessionID) {
		if connection.Client.Closed() {
			c.closeACPConnectionLocked(key)
			c.setACPSessionStatus(stored.AgentProfileID, false, errors.New("外部 Agent 进程已退出"))
			connection = nil
		} else {
			c.touchACPConnection(connection)
			c.setACPSessionStatus(stored.AgentProfileID, true, nil)
			return connection, nil
		}
	}
	profile, ok := c.config.ReadACPSettings().Agent(stored.AgentProfileID)
	if !ok {
		return nil, errors.New("此外部 Agent 配置已不存在，请在设置中重新选择")
	}
	if connection != nil {
		c.closeACPConnectionLocked(key)
	}

	workDir, err := acpWorkingDirectory(key)
	if err != nil {
		return nil, err
	}
	token := acpToken()
	servers, err := c.acpMCPServersLocked(scope, stored.SessionID, token)
	if err != nil {
		c.removePDFBridgeSession(token)
		return nil, err
	}
	launch, err := c.resolveACPAgentLaunch(profile)
	if err != nil {
		c.setACPSessionStatus(profile.ID, false, err)
		c.removePDFBridgeSession(token)
		return nil, err
	}
	client, err := acp.Start(acpOptionsForLaunch(launch, workDir))
	if err != nil {
		c.setACPSessionStatus(profile.ID, false, err)
		c.removePDFBridgeSession(token)
		return nil, err
	}
	connection = &acpChatConnection{
		Key: key, ProfileID: profile.ID, Client: client,
		BridgeToken: token, WorkDir: workDir, CreatedAt: now, LastUsed: now,
	}
	setupCtx, cancel := context.WithTimeout(ctx, acpSetupTimeout)
	defer cancel()
	info, err := client.Initialize(setupCtx)
	if err != nil {
		c.setACPSessionStatus(profile.ID, false, err)
		client.Close()
		c.removePDFBridgeSession(token)
		return nil, err
	}
	c.setACPAuthMethods(profile.ID, authMethodNames(info.AuthMethods))
	connection.Capabilities = info.AgentCapabilities
	if stored.ACPSessionID != "" {
		client.SetUpdateHandler(func(string, acp.SessionUpdate) {})
		var restoreErr error
		definitive := false
		switch {
		case info.AgentCapabilities.SessionCapabilities.SupportsResume():
			restoreErr = client.ResumeSession(setupCtx, stored.ACPSessionID, workDir, servers)
		case info.AgentCapabilities.LoadSession:
			restoreErr = client.LoadSession(setupCtx, stored.ACPSessionID, workDir, servers)
		default:
			restoreErr = errors.New("该 Agent 未声明 session/resume 或 loadSession 恢复能力")
			definitive = true
		}
		if restoreErr != nil {
			c.setACPSessionStatus(profile.ID, false, restoreErr)
			client.Close()
			c.removePDFBridgeSession(token)
			if definitive || acp.IsSessionNotFound(restoreErr) {
				stored.ACPRestoreFailed = true
				_ = c.persistSession(scope, stored)
				return nil, fmt.Errorf("%w，历史记录已保留；请开始新会话：%v", errACPSessionRestore, restoreErr)
			}
			if errors.Is(restoreErr, context.Canceled) || errors.Is(restoreErr, context.DeadlineExceeded) {
				return nil, restoreErr
			}
			return nil, fmt.Errorf("恢复外部 Agent 会话失败，请重试：%w", restoreErr)
		}
		connection.SessionID = stored.ACPSessionID
		c.setACPSessionStatus(profile.ID, true, nil)
		stored.ACPRestoreFailed = false
		if err := c.persistSession(scope, stored); err != nil {
			client.Close()
			c.removePDFBridgeSession(token)
			return nil, err
		}
	} else {
		sessionID, err := client.NewSession(setupCtx, workDir, servers)
		if err != nil {
			c.setACPSessionStatus(profile.ID, false, err)
			client.Close()
			c.removePDFBridgeSession(token)
			return nil, err
		}
		connection.SessionID = sessionID
		c.setACPSessionStatus(profile.ID, true, nil)
		stored.ACPSessionID = sessionID
		stored.ACPRestoreFailed = false
		if err := c.persistSession(scope, stored); err != nil {
			client.Close()
			c.removePDFBridgeSession(token)
			return nil, err
		}
	}
	c.acpMu.Lock()
	if c.acpClosed {
		c.acpMu.Unlock()
		client.Close()
		c.removePDFBridgeSession(token)
		return nil, errACPClosed
	}
	if c.acpConnections == nil {
		c.acpConnections = make(map[string]*acpChatConnection)
	}
	c.acpConnections[key] = connection
	c.acpMu.Unlock()
	c.startACPReaper()
	return connection, nil
}

func (c *ChatService) closeACPConnectionLocked(key string) {
	c.acpMu.Lock()
	connection := c.acpConnections[key]
	if connection != nil {
		delete(c.acpConnections, key)
	}
	c.acpMu.Unlock()
	if connection == nil {
		return
	}
	connection.Client.Close()
	c.removePDFBridgeSession(connection.BridgeToken)
}

func (c *ChatService) closeACPConnection(sessionKey string) {
	c.acpMu.Lock()
	connection := c.acpConnections[sessionKey]
	if connection != nil {
		delete(c.acpConnections, sessionKey)
	}
	c.acpMu.Unlock()
	if connection != nil {
		connection.Client.Close()
		c.removePDFBridgeSession(connection.BridgeToken)
	}
}

// ServiceShutdown is called by Wails when the application exits.
func (c *ChatService) ServiceShutdown() error {
	c.stopACPReaper()
	c.acpMu.Lock()
	c.acpClosed = true
	connections := c.acpConnections
	c.acpConnections = nil
	c.acpMu.Unlock()
	for _, connection := range connections {
		connection.Client.Close()
	}
	c.shutdownPDFMCPBridge()
	return nil
}

func decodeACPImages(images []string) ([]acp.ContentBlock, error) {
	blocks := make([]acp.ContentBlock, 0, len(images))
	for _, image := range images {
		if !strings.HasPrefix(image, "data:image/") {
			return nil, errors.New("图片附件格式无效，请重新添加图片")
		}
		comma := strings.IndexByte(image, ',')
		if comma < 0 {
			return nil, errors.New("图片附件格式无效，请重新添加图片")
		}
		mimeType := strings.TrimPrefix(image[:comma], "data:")
		if semi := strings.IndexByte(mimeType, ';'); semi >= 0 {
			mimeType = mimeType[:semi]
		}
		switch mimeType {
		case "image/png", "image/jpeg", "image/webp", "image/gif":
		default:
			return nil, fmt.Errorf("外部 Agent 不支持此图片格式：%s", mimeType)
		}
		data := image[comma+1:]
		if len(data) > 12<<20 {
			return nil, errors.New("图片附件过大，请压缩后重试")
		}
		if _, err := base64.StdEncoding.DecodeString(data); err != nil {
			return nil, errors.New("图片附件编码无效，请重新添加图片")
		}
		blocks = append(blocks, acp.ContentBlock{Type: "image", Data: data, MimeType: mimeType})
	}
	return blocks, nil
}

func acpPromptText(text string, pdf *PDFQuestion) string {
	if pdf == nil {
		return text
	}
	message := pdfSelectionMessage(*pdf)
	message += "\n\n" + pdfEvidenceInstruction
	if pdf.Tools {
		message += "\n你可以使用 search_pdf 和 read_pdf_page 查阅当前打开的 PDF；不要请求文件路径。"
		if pdf.Proactive {
			message += "\n" + proactivePDFInstruction
		} else {
			message += "\n优先依据已提供的摘录回答；只在需要更多上下文时使用 PDF 工具。"
		}
	} else {
		message += "\n当前未启用 PDF 工具，请仅依据选中文字和已提供的摘录回答。"
	}
	return message
}

func acpToolStatus(update acp.SessionUpdate) string {
	title := strings.TrimSpace(update.Title)
	if title == "" {
		title = strings.TrimSpace(update.Name)
	}
	if title != "" {
		return "正在使用工具：" + clipACPText(title, 60)
	}
	switch update.Status {
	case "completed":
		return "工具执行完成"
	case "failed":
		return "工具执行失败"
	default:
		return "正在使用工具"
	}
}

func (c *ChatService) streamACPSessionQuestion(ctx context.Context, emit func(string, any), scope *chatScopeMeta, stored *storedChatSession, text string, imagePaths []string, requestID string, pdf *PDFQuestion, callback func(string) error) (sources []PDFSource, err error) {
	connection, err := c.ensureACPConnectionLocked(ctx, scope, stored, pdf != nil && pdf.Tools)
	if err != nil {
		return nil, err
	}
	c.setACPTurnActive(connection, true)
	defer c.setACPTurnActive(connection, false)

	images, err := decodeACPImages(imagePaths)
	if err != nil {
		return nil, err
	}
	if len(images) > 0 && !connection.Capabilities.PromptCapabilities.Image {
		return nil, errors.New("此外部 Agent 未声明图片输入能力，请移除图片附件后重试")
	}
	blocks := make([]acp.ContentBlock, 0, len(images)+1)
	blocks = append(blocks, images...)
	blocks = append(blocks, acp.ContentBlock{Type: "text", Text: acpPromptText(text, pdf)})

	if pdf != nil {
		defer func() { sources = c.finishPDFTurn(connection.BridgeToken, requestID) }()
		c.beginPDFTurn(connection.BridgeToken, requestID, scope, stored.SessionID, pdf)
	}
	if err := c.pinSessionAgentLocked(scope, stored); err != nil {
		return nil, err
	}

	timeouts := c.acpTimeouts.resolved()
	totalCtx, cancelTotal := context.WithTimeoutCause(ctx, acpTotalTimeout, errACPPromptTimeout)
	defer cancelTotal()
	promptCtx, cancel := context.WithCancelCause(totalCtx)
	defer cancel(nil)
	timer := time.AfterFunc(timeouts.firstResponse, func() { cancel(errACPPromptTimeout) })
	defer timer.Stop()
	connection.Client.SetUpdateHandler(func(sessionID string, update acp.SessionUpdate) {
		if sessionID != connection.SessionID || promptCtx.Err() != nil {
			return
		}
		timer.Reset(timeouts.idle)
		switch update.SessionUpdate {
		case "agent_message_chunk":
			if update.Content == nil || update.Content.Type != "text" || update.Content.Text == "" {
				return
			}
			_ = callback(update.Content.Text)
		case "agent_thought_chunk":
			emitChunkOn(emit, streamChunk{Status: "思考中"})
		case "tool_call", "tool_call_update":
			status := acpToolStatus(update)
			if update.SessionUpdate == "tool_call_update" && update.Status == "completed" {
				status = "工具执行完成"
			}
			emitChunkOn(emit, streamChunk{Status: status})
		case "plan":
			emitChunkOn(emit, streamChunk{Status: "正在规划"})
		}
	})
	connection.Client.SetPermissionHandler(func(permissionCtx context.Context, request acp.PermissionRequest) acp.PermissionOutcome {
		if request.SessionID != connection.SessionID {
			return acp.CancelledPermission()
		}
		return c.handleACPPermission(permissionCtx, requestID, request)
	})
	result, err := connection.Client.Prompt(promptCtx, connection.SessionID, blocks)
	c.cancelACPPermissions(requestID)
	connection.Client.SetUpdateHandler(func(string, acp.SessionUpdate) {})
	connection.Client.SetPermissionHandler(nil)
	if err != nil || result.StopReason == "cancelled" {
		displayErr, retire := acpPromptFailure(ctx, promptCtx, err)
		if !errors.Is(displayErr, context.Canceled) {
			c.setACPSessionStatus(connection.ProfileID, false, displayErr)
		}
		if retire || connection.Client.Closed() {
			c.retireACPConnection(connection)
		}
		return nil, displayErr
	}
	c.setACPSessionStatus(connection.ProfileID, true, nil)
	return nil, nil
}

var errACPPromptTimeout = errors.New("外部 Agent 响应超时，请重试")

// acpPromptFailure handles failed prompts and the Agent's cancelled stop reason.
func acpPromptFailure(parentCtx, promptCtx context.Context, err error) (displayErr error, retire bool) {
	var processErr *acp.ProcessError
	switch {
	case errors.Is(err, acp.ErrCancelNotAcknowledged):
		displayErr, retire = acp.ErrCancelNotAcknowledged, true
	case errors.Is(err, acp.ErrConnectionClosed), errors.As(err, &processErr):
		displayErr, retire = err, true
	case errors.Is(err, context.DeadlineExceeded) ||
		((err == nil || errors.Is(err, context.Canceled)) && errors.Is(context.Cause(promptCtx), errACPPromptTimeout)):
		displayErr, retire = errACPPromptTimeout, true
	case err == nil || errors.Is(err, context.Canceled):
		displayErr = errors.New("外部 Agent 已取消本次请求")
	default:
		displayErr = err
	}
	if errors.Is(parentCtx.Err(), context.Canceled) {
		displayErr = context.Canceled
	}
	return displayErr, retire
}

func emitChunkOn(emit func(string, any), chunk streamChunk) {
	emit("chat_chunk", chunk)
}

func (c *ChatService) handleACPPermission(ctx context.Context, requestID string, request acp.PermissionRequest) acp.PermissionOutcome {
	choices := make(map[string]acp.PermissionOption)
	view := make([]acpPermissionChoice, 0, len(request.Options)+1)
	hasDeny := false
	for _, option := range request.Options {
		switch option.Kind {
		case "allow_once":
			choices[option.OptionID] = option
			view = append(view, acpPermissionChoice{ID: option.OptionID, Kind: option.Kind})
		case "reject_once":
			choices[option.OptionID] = option
			view = append(view, acpPermissionChoice{ID: option.OptionID, Kind: option.Kind})
			hasDeny = true
		}
	}
	pending := &acpPendingPermission{requestID: requestID, choices: choices, result: make(chan acp.PermissionOutcome, 1)}
	if !hasDeny {
		view = append(view, acpPermissionChoice{ID: "", Kind: "reject_once"})
	}
	// Scope the UI identifier to this request so ids from different sessions
	// or Agent processes can never collide in the pending map.
	permissionID := requestID + ":" + acpToken()
	c.acpPermissions.Store(permissionID, pending)
	c.emit("acp_permission_request:"+requestID, acpPermissionPayload{
		RequestID: requestID, PermissionID: permissionID,
		Title: clipACPText(strings.TrimSpace(request.ToolCall.Title), 160),
		Kind:  request.ToolCall.Kind, ToolCallID: request.ToolCall.ToolCallID, Options: view,
	})
	defer c.acpPermissions.Delete(permissionID)
	select {
	case outcome := <-pending.result:
		return outcome
	case <-ctx.Done():
		return acp.CancelledPermission()
	}
}

// ResolveACPPermission answers one pending permission request. Empty optionID
// denies; the only grant option accepted is an allow_once option.
func (c *ChatService) ResolveACPPermission(requestID, permissionID, optionID string) error {
	value, ok := c.acpPermissions.Load(permissionID)
	if !ok {
		return errors.New("此权限请求已失效")
	}
	pending := value.(*acpPendingPermission)
	if pending.requestID != requestID {
		return errors.New("此权限请求不属于当前对话")
	}
	if !c.acpPermissions.CompareAndDelete(permissionID, value) {
		return errors.New("此权限请求已失效")
	}
	if optionID == "" {
		pending.result <- acp.CancelledPermission()
		c.emit("acp_permission_closed:"+requestID, map[string]string{"permissionId": permissionID})
		return nil
	}
	option, ok := pending.choices[optionID]
	if !ok || option.Kind != "allow_once" && option.Kind != "reject_once" {
		pending.result <- acp.CancelledPermission()
		c.emit("acp_permission_closed:"+requestID, map[string]string{"permissionId": permissionID})
		return errors.New("不支持的权限选项")
	}
	pending.result <- acp.SelectedOption(optionID)
	c.emit("acp_permission_closed:"+requestID, map[string]string{"permissionId": permissionID})
	return nil
}

func (c *ChatService) cancelACPPermissions(requestID string) {
	c.acpPermissions.Range(func(key, value any) bool {
		pending := value.(*acpPendingPermission)
		if pending.requestID != requestID {
			return true
		}
		if c.acpPermissions.CompareAndDelete(key, value) {
			select {
			case pending.result <- acp.CancelledPermission():
			default:
			}
			c.emit("acp_permission_closed:"+requestID, map[string]string{"permissionId": key.(string)})
		}
		return true
	})
}

func clipACPText(text string, limit int) string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) <= limit {
		return string(runes)
	}
	return string(runes[:limit]) + "…"
}

// streamACPSessionTurn saves the local transcript and citation metadata around
// one external-agent turn. History is never replayed to the Agent.
func (c *ChatService) streamACPSessionTurn(ctx context.Context, emit func(string, any), scope *chatScopeMeta, stored *storedChatSession, text string, imagePaths []string, requestID string, pdf *PDFQuestion) {
	var anchors []PDFAnchor
	if pdf != nil {
		anchors = pdf.selectionAnchors()
	}
	var full strings.Builder
	callback := func(chunk string) error {
		if chunk == "" {
			return nil
		}
		full.WriteString(chunk)
		emit("chat_chunk", streamChunk{Text: chunk})
		return nil
	}
	sources, err := c.streamACPSessionQuestion(ctx, emit, scope, stored, text, imagePaths, requestID, pdf, callback)
	if err == nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		emit("chat_stream_error", streamErrorMessage(ctx, err))
		return
	}
	answer := full.String()
	if strings.TrimSpace(answer) == "" {
		emit("chat_stream_error", "外部 Agent 没有返回文字回答")
		return
	}

	now := time.Now()
	timestamp := now.Format(time.RFC3339Nano)
	stored.UpdatedAt = now.Format(time.RFC3339)
	stored.Messages = append(stored.Messages,
		ChatMessageRecord{Role: "user", Content: text, Attachments: imagePaths, PDFAnchors: anchors, CreatedAt: timestamp},
		ChatMessageRecord{Role: "assistant", Content: answer, PDFSources: sources, CreatedAt: timestamp},
	)
	stored.MessageCount = len(stored.Messages)
	stored.LastMessagePreview = clippedPreview(answer)
	stored.AgentPinned = true
	stored.ACPRestoreFailed = false
	if shouldGenerateSessionTitle(stored) {
		stored.Title = extractTitleFromFirstMessage(text)
	}
	if err := beginChatStreamSave(ctx); err != nil {
		emit("chat_stream_error", streamErrorMessage(ctx, err))
		return
	}
	if err := c.persistSession(scope, stored); err != nil {
		emit("chat_stream_error", err.Error())
		return
	}
	emit("chat_done", answer)
}
