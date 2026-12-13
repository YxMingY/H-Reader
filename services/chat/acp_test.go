package chat

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"hreader/llmkit"
	"hreader/services/acp"
	"hreader/services/acp/registry"
	"hreader/services/config"
)

var acpTestBinaries struct {
	once   sync.Once
	peer   string
	bridge string
	err    error
}

func buildACPTestBinaries(t *testing.T) (string, string) {
	t.Helper()
	acpTestBinaries.once.Do(func() {
		_, file, _, _ := runtime.Caller(0)
		root := filepath.Dir(filepath.Dir(filepath.Dir(file)))
		dir, err := os.MkdirTemp("", "hreader-acp-test-")
		if err != nil {
			acpTestBinaries.err = err
			return
		}
		build := func(target, pkg string) string {
			if runtime.GOOS == "windows" {
				target += ".exe"
			}
			output := filepath.Join(dir, target)
			cmd := exec.Command("go", "build", "-o", output, pkg)
			cmd.Dir = root
			cmd.Env = os.Environ()
			if combined, err := cmd.CombinedOutput(); err != nil {
				acpTestBinaries.err = &buildError{err: err, output: string(combined)}
				return ""
			}
			return output
		}
		acpTestBinaries.peer = build("acppeer", "./services/chat/testdata/acppeer")
		acpTestBinaries.bridge = build("mcpbridge", "./services/chat/testdata/mcpbridge")
	})
	if acpTestBinaries.err != nil {
		t.Fatalf("build ACP test peers: %v", acpTestBinaries.err)
	}
	return acpTestBinaries.peer, acpTestBinaries.bridge
}

type buildError struct {
	err    error
	output string
}

func (e *buildError) Error() string { return e.err.Error() + "\n" + e.output }

type capturedEvent struct {
	name string
	data any
}

func newACPTestService(t *testing.T) *ChatService {
	t.Helper()
	isolatedAPIConfig(t)
	cfg, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	return newChatService(cfg, llmkit.NewClient)
}

func captureEvents(service *ChatService, handle func(name string, payload any)) <-chan capturedEvent {
	events := make(chan capturedEvent, 128)
	service.emitEvent = func(name string, payload any) bool {
		events <- capturedEvent{name: name, data: payload}
		if handle != nil {
			handle(name, payload)
		}
		return false
	}
	return events
}

func waitStreamResult(t *testing.T, events <-chan capturedEvent, requestID string) (string, error) {
	t.Helper()
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	for {
		select {
		case event := <-events:
			if event.name == "chat_done:"+requestID {
				text, _ := event.data.(string)
				return text, nil
			}
			if event.name == "chat_stream_error:"+requestID {
				text, _ := event.data.(string)
				return "", &streamTestError{text}
			}
		case <-timer.C:
			t.Fatalf("timed out waiting for request %s", requestID)
		}
	}
}

type streamTestError struct{ message string }

func (e *streamTestError) Error() string { return e.message }

func waitForEvent(t *testing.T, events <-chan capturedEvent, name string) any {
	t.Helper()
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	for {
		select {
		case event := <-events:
			if event.name == name {
				return event.data
			}
		case <-timer.C:
			t.Fatalf("timed out waiting for %s", name)
		}
	}
}

func saveACPTestAgent(t *testing.T, service *ChatService, peer, mode, logPath string) string {
	t.Helper()
	view, err := service.SaveACPAgent(ACPSaveAgentInput{ACPAgentInput: ACPAgentInput{
		Name: "Synthetic ACP", Executable: peer,
		Args: []string{"--mode=" + mode, "--log=" + logPath},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Agents) != 1 {
		t.Fatalf("unexpected agents: %+v", view)
	}
	return view.Agents[0].ID
}

func readACPTestLog(t *testing.T, path string) []map[string]any {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var entries []map[string]any
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		var entry map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil {
			t.Fatalf("invalid peer log: %v", err)
		}
		entries = append(entries, entry)
	}
	return entries
}

func waitForACPConnectionClosed(t *testing.T, service *ChatService) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		service.acpMu.Lock()
		closed := false
		for _, connection := range service.acpConnections {
			if connection.Client.Closed() {
				closed = true
				break
			}
		}
		service.acpMu.Unlock()
		if closed {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("agent process never reported as closed")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestACPStartsNewProcessAfterIdleExit(t *testing.T) {
	peer, _ := buildACPTestBinaries(t)
	service := newACPTestService(t)
	logPath := filepath.Join(t.TempDir(), "peer.jsonl")
	profileID := saveACPTestAgent(t, service, peer, "exit-after-prompt", logPath)
	summary, err := service.CreateSessionWithAgent("library", "", "Exit recovery", AgentChoice{Kind: "acp", ProfileID: profileID})
	if err != nil {
		t.Fatal(err)
	}
	events := captureEvents(service, nil)
	if err := service.StreamSessionQuestion("library", "", summary.SessionID, "first turn", nil, "exit-first"); err != nil {
		t.Fatal(err)
	}
	if _, err := waitStreamResult(t, events, "exit-first"); err != nil {
		t.Fatal(err)
	}
	waitForACPConnectionClosed(t, service)
	if err := service.StreamSessionQuestion("library", "", summary.SessionID, "second turn", nil, "exit-second"); err != nil {
		t.Fatal(err)
	}
	answer, err := waitStreamResult(t, events, "exit-second")
	if err != nil {
		t.Fatalf("session was not reusable after the agent exited: %v", err)
	}
	if !strings.Contains(answer, "Mock ACP answer") {
		t.Fatalf("unexpected answer after restart: %q", answer)
	}
	starts := 0
	for _, entry := range readACPTestLog(t, logPath) {
		if entry["event"] == "start" {
			starts++
		}
	}
	if starts < 2 {
		t.Fatalf("agent was not restarted: %d process starts", starts)
	}
	if settings := service.GetACPSettings(); len(settings.Agents) != 1 || !settings.Agents[0].SessionReady {
		t.Fatalf("restarted session is not ready: %+v", settings.Agents)
	}
	service.ServiceShutdown()
}

func testACPPromptTimeout(t *testing.T, mode string, timeouts acpPromptTimeouts) {
	t.Helper()
	peer, _ := buildACPTestBinaries(t)
	service := newACPTestService(t)
	service.acpTimeouts = timeouts
	logPath := filepath.Join(t.TempDir(), "stalled-peer.jsonl")
	profileID := saveACPTestAgent(t, service, peer, mode, logPath)
	summary, err := service.CreateSessionWithAgent("library", "", "Stall recovery", AgentChoice{Kind: "acp", ProfileID: profileID})
	if err != nil {
		t.Fatal(err)
	}
	events := captureEvents(service, nil)
	if err := service.StreamSessionQuestion("library", "", summary.SessionID, "never answer", nil, "stall-turn"); err != nil {
		t.Fatal(err)
	}
	if _, err := waitStreamResult(t, events, "stall-turn"); err == nil {
		t.Fatal("stalled prompt did not fail")
	}
	settings := service.GetACPSettings()
	if len(settings.Agents) != 1 {
		t.Fatalf("unexpected agents: %+v", settings.Agents)
	}
	if settings.Agents[0].SessionReady {
		t.Fatalf("stalled prompt left the session ready: %+v", settings.Agents[0])
	}
	if !strings.Contains(settings.Agents[0].SessionError, "响应超时") {
		t.Fatalf("stalled prompt error is not user-facing: %+v", settings.Agents[0])
	}
	service.ServiceShutdown()
}

func TestACPFirstResponseTimeoutClearsReadiness(t *testing.T) {
	testACPPromptTimeout(t, "stall", acpPromptTimeouts{firstResponse: 200 * time.Millisecond})
}

func TestACPIdleTimeoutClearsReadiness(t *testing.T) {
	testACPPromptTimeout(t, "stall-after-update", acpPromptTimeouts{
		firstResponse: 2 * time.Second, idle: 200 * time.Millisecond,
	})
}

func TestACPRoutingPinsAgentAndKeepsPromptLocal(t *testing.T) {
	peer, _ := buildACPTestBinaries(t)
	service := newACPTestService(t)
	logPath := filepath.Join(t.TempDir(), "peer.jsonl")
	profileID := saveACPTestAgent(t, service, peer, "basic", logPath)
	if _, err := service.SaveAPIProfile(APIProfileInput{
		Name: "Synthetic", Provider: "openai", APIKey: "sk-synthetic-acp-secret", Models: []string{"synthetic-model"},
	}); err != nil {
		t.Fatal(err)
	}
	bookPath := filepath.Join(t.TempDir(), "synthetic-book.pdf")
	if err := os.WriteFile(bookPath, []byte("synthetic PDF bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	summary, err := service.CreateSessionWithAgent("book", bookPath, "ACP chat", AgentChoice{Kind: "acp", ProfileID: profileID})
	if err != nil {
		t.Fatal(err)
	}
	if summary.Agent.Kind != "acp" || summary.Agent.ProfileID != profileID || summary.Agent.Pinned {
		t.Fatalf("unexpected initial agent: %+v", summary.Agent)
	}
	events := captureEvents(service, nil)
	if err := service.StreamSessionQuestion("book", bookPath, summary.SessionID, "synthetic question", nil, "acp-routing"); err != nil {
		t.Fatal(err)
	}
	answer, err := waitStreamResult(t, events, "acp-routing")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(answer, "Mock ACP answer [S1]") {
		t.Fatalf("unexpected answer: %q", answer)
	}
	if strings.Contains(answer, "WRONG SESSION ANSWER") {
		t.Fatalf("an update for another session was appended: %q", answer)
	}
	detail, err := service.LoadSession("book", bookPath, summary.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Messages) != 2 || !detail.Summary.Agent.Pinned {
		t.Fatalf("agent was not pinned after the first turn: %+v", detail.Summary)
	}
	if detail.Messages[0].Content != "synthetic question" {
		t.Fatalf("local transcript was not saved: %+v", detail.Messages)
	}
	if _, err := service.SetSessionAgent("book", bookPath, summary.SessionID, AgentChoice{Kind: "builtin"}); err == nil {
		t.Fatal("changing the agent after the first turn succeeded")
	}
	if _, err := service.RollbackSessionMessages("book", bookPath, summary.SessionID, 1); err == nil {
		t.Fatal("external chats must reject rollback")
	}
	entries := readACPTestLog(t, logPath)
	var prompt string
	for _, entry := range entries {
		if entry["event"] == "prompt" {
			prompt, _ = entry["text"].(string)
		}
	}
	if !strings.Contains(prompt, "synthetic question") {
		t.Fatalf("agent did not receive the question: %q", prompt)
	}
	for _, forbidden := range []string{bookPath, "sk-synthetic-acp-secret", "synthetic-book.pdf"} {
		if strings.Contains(prompt, forbidden) {
			t.Fatalf("prompt exposed %q: %q", forbidden, prompt)
		}
	}
	service.ServiceShutdown()
}

func TestDetectCodexACPNPMInstallation(t *testing.T) {
	nodeRuntime, found := registry.FindNodeRuntime()
	if !found {
		t.Skip("Node.js is not available")
	}
	nodePath := nodeRuntime.Node
	dir, _ := isolatedAPIConfig(t)
	entry := filepath.Join(dir, "node_modules", "@agentclientprotocol", "codex-acp", "dist", "index.js")
	if err := os.MkdirAll(filepath.Dir(entry), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(entry, []byte("// synthetic adapter\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(nodePath))
	t.Setenv("ProgramFiles", filepath.Join(dir, "missing-program-files"))
	t.Setenv("ProgramFiles(x86)", filepath.Join(dir, "missing-program-files-x86"))
	t.Setenv("LOCALAPPDATA", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("npm_config_prefix", "")
	detection := registry.DetectLocal("codex-acp")
	if !detection.Ready || len(detection.ACP) != 1 {
		t.Fatalf("npm Codex ACP was not detected: %+v", detection)
	}
	candidate := detection.ACP[0]
	if candidate.Source != "npm" {
		t.Fatalf("unexpected Codex ACP source: %+v", candidate)
	}
	if !strings.EqualFold(filepath.Clean(candidate.Executable), filepath.Clean(nodePath)) ||
		len(candidate.Args) != 1 || !strings.EqualFold(filepath.Clean(candidate.Args[0]), filepath.Clean(entry)) {
		t.Fatalf("unexpected npm launch command: %+v", candidate)
	}
}

func TestOptInOfficialCodexACPAdapterInitializes(t *testing.T) {
	entry := strings.TrimSpace(os.Getenv("HREADER_QA_CODEX_ACP_ENTRY"))
	if entry == "" {
		t.Skip("set HREADER_QA_CODEX_ACP_ENTRY to an installed Codex ACP dist/index.js")
	}
	if info, err := os.Stat(entry); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("HREADER_QA_CODEX_ACP_ENTRY is not a file: %v", err)
	}
	nodeRuntime, found := registry.FindNodeRuntime()
	if !found {
		t.Skip("Node.js is not available")
	}
	nodePath := nodeRuntime.Node
	client, err := acp.Start(acp.Options{
		Executable: nodePath, Args: []string{entry}, Dir: t.TempDir(),
		Env: isolatedCodexChildEnv(t.TempDir()),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	info, err := client.Initialize(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if info.ProtocolVersion != 1 {
		t.Fatalf("unexpected official adapter protocol version: %d", info.ProtocolVersion)
	}
}

// isolatedCodexChildEnv keeps the opt-in adapter away from the real user's
// Codex state. It only affects the child process.
func isolatedCodexChildEnv(codexHome string) []string {
	blocked := map[string]bool{
		"HOME": true, "USERPROFILE": true, "APPDATA": true, "LOCALAPPDATA": true,
		"XDG_CONFIG_HOME": true, "XDG_DATA_HOME": true, "XDG_CACHE_HOME": true,
		"CODEX_HOME": true,
	}
	var env []string
	for _, item := range acpEnvironment() {
		name, _, _ := strings.Cut(item, "=")
		if blocked[strings.ToUpper(name)] {
			continue
		}
		env = append(env, item)
	}
	return append(env,
		"HOME="+codexHome, "USERPROFILE="+codexHome, "APPDATA="+codexHome,
		"LOCALAPPDATA="+codexHome, "XDG_CONFIG_HOME="+codexHome,
		"XDG_DATA_HOME="+codexHome, "XDG_CACHE_HOME="+codexHome,
		"CODEX_HOME="+codexHome,
	)
}

func TestACPConnectionTestAndSharedDefault(t *testing.T) {
	peer, _ := buildACPTestBinaries(t)
	service := newACPTestService(t)
	logPath := filepath.Join(t.TempDir(), "test.jsonl")
	profileID := saveACPTestAgent(t, service, peer, "basic", logPath)
	result, err := service.TestACPAgent(ACPAgentInput{
		ID: profileID, Name: "Synthetic ACP", Executable: peer, Args: []string{"--mode=basic"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.AgentName != "Synthetic ACP" || result.ProtocolVersion != 1 || !result.SupportsImages || !result.SupportsResume {
		t.Fatalf("unexpected connection test result: %+v", result)
	}
	if _, err := service.SetDefaultACPProfile(profileID); err != nil {
		t.Fatal(err)
	}
	summary, err := service.CreateSession("library", "", "Default chat")
	if err != nil {
		t.Fatal(err)
	}
	if summary.Agent.Kind != "acp" || summary.Agent.ProfileID != profileID {
		t.Fatalf("default ACP agent was not used: %+v", summary.Agent)
	}
	service.ServiceShutdown()
}

func TestACPRejectsImagesWhenAgentLacksCapability(t *testing.T) {
	peer, _ := buildACPTestBinaries(t)
	service := newACPTestService(t)
	logPath := filepath.Join(t.TempDir(), "no-images.jsonl")
	profileID := saveACPTestAgent(t, service, peer, "no-images", logPath)
	summary, err := service.CreateSessionWithAgent("library", "", "Image chat", AgentChoice{Kind: "acp", ProfileID: profileID})
	if err != nil {
		t.Fatal(err)
	}
	events := captureEvents(service, nil)
	if err := service.StreamSessionQuestion("library", "", summary.SessionID, "what is this", []string{"data:image/png;base64,AAAA"}, "image"); err != nil {
		t.Fatal(err)
	}
	if _, err := waitStreamResult(t, events, "image"); err == nil || !strings.Contains(err.Error(), "图片") {
		t.Fatalf("unexpected image capability error: %v", err)
	}
	detail, err := service.LoadSession("library", "", summary.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Messages) != 0 {
		t.Fatalf("unsupported image turn was saved: %+v", detail.Messages)
	}
	if detail.Summary.Agent.Pinned {
		t.Fatal("pre-dispatch validation failure pinned the agent")
	}
	for _, entry := range readACPTestLog(t, logPath) {
		if entry["event"] == "prompt" {
			t.Fatal("the image prompt was sent despite the missing capability")
		}
	}
	service.ServiceShutdown()
}

func TestACPRestoreFailureKeepsHistoryAndAllowsNewChat(t *testing.T) {
	peer, _ := buildACPTestBinaries(t)
	service := newACPTestService(t)
	firstLog := filepath.Join(t.TempDir(), "first.jsonl")
	profileID := saveACPTestAgent(t, service, peer, "basic", firstLog)
	bookPath := filepath.Join(t.TempDir(), "synthetic-book.pdf")
	if err := os.WriteFile(bookPath, []byte("synthetic PDF bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	summary, err := service.CreateSessionWithAgent("book", bookPath, "Restore chat", AgentChoice{Kind: "acp", ProfileID: profileID})
	if err != nil {
		t.Fatal(err)
	}
	events := captureEvents(service, nil)
	if err := service.StreamSessionQuestion("book", bookPath, summary.SessionID, "first question", nil, "first"); err != nil {
		t.Fatal(err)
	}
	if _, err := waitStreamResult(t, events, "first"); err != nil {
		t.Fatal(err)
	}
	service.ServiceShutdown()

	cfg, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	restarted := newChatService(cfg, llmkit.NewClient)
	if _, err := restarted.SaveACPAgent(ACPSaveAgentInput{ACPAgentInput: ACPAgentInput{
		ID: profileID, Name: "Synthetic ACP", Executable: peer,
		Args: []string{"--mode=restore-fail", "--log=" + filepath.Join(t.TempDir(), "restore.jsonl")},
	}}); err != nil {
		t.Fatal(err)
	}
	events = captureEvents(restarted, nil)
	if err := restarted.StreamSessionQuestion("book", bookPath, summary.SessionID, "follow-up", nil, "restore"); err != nil {
		t.Fatal(err)
	}
	if _, err := waitStreamResult(t, events, "restore"); err == nil || !strings.Contains(err.Error(), "无法恢复外部 Agent 会话") {
		t.Fatalf("unexpected restore error: %v", err)
	}
	detail, err := restarted.LoadSession("book", bookPath, summary.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Messages) != 2 || !detail.Summary.Agent.RestoreFailed {
		t.Fatalf("history or restore state was not preserved: %+v", detail)
	}
	newSummary, err := restarted.CreateSessionWithAgent("book", bookPath, "Fresh chat", AgentChoice{Kind: "acp", ProfileID: profileID})
	if err != nil {
		t.Fatal(err)
	}
	events = captureEvents(restarted, nil)
	if err := restarted.StreamSessionQuestion("book", bookPath, newSummary.SessionID, "fresh question", nil, "fresh"); err != nil {
		t.Fatal(err)
	}
	if _, err := waitStreamResult(t, events, "fresh"); err != nil {
		t.Fatal(err)
	}
	restarted.ServiceShutdown()
}

func TestACPInitializationFailureBeforeDispatchRemainsSelectable(t *testing.T) {
	peer, _ := buildACPTestBinaries(t)
	service := newACPTestService(t)
	profileID := saveACPTestAgent(t, service, peer, "auth-required", filepath.Join(t.TempDir(), "auth.jsonl"))
	summary, err := service.CreateSessionWithAgent("library", "", "Auth chat", AgentChoice{Kind: "acp", ProfileID: profileID})
	if err != nil {
		t.Fatal(err)
	}
	events := captureEvents(service, nil)
	if err := service.StreamSessionQuestion("library", "", summary.SessionID, "before auth", nil, "auth"); err != nil {
		t.Fatal(err)
	}
	if _, err := waitStreamResult(t, events, "auth"); err == nil || !strings.Contains(err.Error(), "登录") {
		t.Fatalf("unexpected auth error: %v", err)
	}
	detail, err := service.LoadSession("library", "", summary.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Summary.Agent.Pinned || len(detail.Messages) != 0 {
		t.Fatalf("initialization failure pinned the agent: %+v", detail)
	}
	if _, err := service.SetSessionAgent("library", "", summary.SessionID, AgentChoice{Kind: "builtin"}); err != nil {
		t.Fatalf("agent remained locked after a pre-dispatch failure: %v", err)
	}
	service.ServiceShutdown()
}

func TestACPTransientRestoreFailureRemainsRetryable(t *testing.T) {
	peer, _ := buildACPTestBinaries(t)
	service := newACPTestService(t)
	profileID := saveACPTestAgent(t, service, peer, "basic", filepath.Join(t.TempDir(), "basic.jsonl"))
	bookPath := filepath.Join(t.TempDir(), "synthetic-book.pdf")
	if err := os.WriteFile(bookPath, []byte("synthetic PDF bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	summary, err := service.CreateSessionWithAgent("book", bookPath, "Retry chat", AgentChoice{Kind: "acp", ProfileID: profileID})
	if err != nil {
		t.Fatal(err)
	}
	events := captureEvents(service, nil)
	if err := service.StreamSessionQuestion("book", bookPath, summary.SessionID, "first", nil, "retry-first"); err != nil {
		t.Fatal(err)
	}
	if _, err := waitStreamResult(t, events, "retry-first"); err != nil {
		t.Fatal(err)
	}
	service.ServiceShutdown()

	cfg, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	restarted := newChatService(cfg, llmkit.NewClient)
	if _, err := restarted.SaveACPAgent(ACPSaveAgentInput{ACPAgentInput: ACPAgentInput{
		ID: profileID, Name: "Synthetic ACP", Executable: peer,
		Args: []string{"--mode=restore-transient", "--log=" + filepath.Join(t.TempDir(), "transient.jsonl")},
	}}); err != nil {
		t.Fatal(err)
	}
	events = captureEvents(restarted, nil)
	if err := restarted.StreamSessionQuestion("book", bookPath, summary.SessionID, "second", nil, "retry-second"); err != nil {
		t.Fatal(err)
	}
	if _, err := waitStreamResult(t, events, "retry-second"); err == nil ||
		!strings.Contains(err.Error(), "请重试") || strings.Contains(err.Error(), "开始新会话") {
		t.Fatalf("transient restore error was treated as irreversible: %v", err)
	}
	detail, err := restarted.LoadSession("book", bookPath, summary.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Summary.Agent.RestoreFailed || len(detail.Messages) != 2 {
		t.Fatalf("transient restore failure changed the saved state: %+v", detail)
	}
	restarted.ServiceShutdown()
}

func TestACPLoadRestoreDropsReplayedHistory(t *testing.T) {
	peer, _ := buildACPTestBinaries(t)
	service := newACPTestService(t)
	profileID := saveACPTestAgent(t, service, peer, "basic", filepath.Join(t.TempDir(), "basic.jsonl"))
	bookPath := filepath.Join(t.TempDir(), "synthetic-book.pdf")
	if err := os.WriteFile(bookPath, []byte("synthetic PDF bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	summary, err := service.CreateSessionWithAgent("book", bookPath, "Load chat", AgentChoice{Kind: "acp", ProfileID: profileID})
	if err != nil {
		t.Fatal(err)
	}
	events := captureEvents(service, nil)
	if err := service.StreamSessionQuestion("book", bookPath, summary.SessionID, "first", nil, "load-first"); err != nil {
		t.Fatal(err)
	}
	if _, err := waitStreamResult(t, events, "load-first"); err != nil {
		t.Fatal(err)
	}
	service.ServiceShutdown()

	cfg, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	restarted := newChatService(cfg, llmkit.NewClient)
	if _, err := restarted.SaveACPAgent(ACPSaveAgentInput{ACPAgentInput: ACPAgentInput{
		ID: profileID, Name: "Synthetic ACP", Executable: peer,
		Args: []string{"--mode=load", "--log=" + filepath.Join(t.TempDir(), "load.jsonl")},
	}}); err != nil {
		t.Fatal(err)
	}
	events = captureEvents(restarted, nil)
	if err := restarted.StreamSessionQuestion("book", bookPath, summary.SessionID, "second", nil, "load-second"); err != nil {
		t.Fatal(err)
	}
	answer, err := waitStreamResult(t, events, "load-second")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(answer, "REPLAYED HISTORY") {
		t.Fatalf("replayed history leaked into the answer: %q", answer)
	}
	detail, err := restarted.LoadSession("book", bookPath, summary.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Messages) != 4 {
		t.Fatalf("local transcript was duplicated or lost: %+v", detail.Messages)
	}
	for _, message := range detail.Messages {
		if strings.Contains(message.Content, "REPLAYED HISTORY") {
			t.Fatalf("replayed history was stored locally: %+v", message)
		}
	}
	restarted.ServiceShutdown()
}

func TestACPPermissionDenySelectsTheRejectOption(t *testing.T) {
	service := &ChatService{}
	pending := &acpPendingPermission{
		requestID: "request", choices: map[string]acp.PermissionOption{
			"reject-once": {OptionID: "reject-once", Kind: "reject_once"},
		},
		result: make(chan acp.PermissionOutcome, 1),
	}
	service.acpPermissions.Store("request:permission", pending)
	if err := service.ResolveACPPermission("request", "request:permission", "reject-once"); err != nil {
		t.Fatal(err)
	}
	outcome := <-pending.result
	if outcome.Outcome != "selected" || outcome.OptionID != "reject-once" {
		t.Fatalf("deny did not select the Agent reject option: %+v", outcome)
	}
}

func TestACPPermissionOnlyOffersGrantOnceOrDeny(t *testing.T) {
	peer, _ := buildACPTestBinaries(t)
	service := newACPTestService(t)
	logPath := filepath.Join(t.TempDir(), "permission.jsonl")
	profileID := saveACPTestAgent(t, service, peer, "permission", logPath)
	summary, err := service.CreateSessionWithAgent("library", "", "Permission chat", AgentChoice{Kind: "acp", ProfileID: profileID})
	if err != nil {
		t.Fatal(err)
	}
	var seen bool
	events := captureEvents(service, func(name string, payload any) {
		if !strings.HasPrefix(name, "acp_permission_request:") {
			return
		}
		request, ok := payload.(acpPermissionPayload)
		if !ok {
			t.Errorf("unexpected permission payload: %T", payload)
			return
		}
		seen = true
		if !strings.HasPrefix(request.PermissionID, request.RequestID+":") {
			t.Errorf("permission id is not scoped to its request: %q", request.PermissionID)
		}
		var grant, deny bool
		for _, option := range request.Options {
			if option.Kind == "allow_always" {
				t.Errorf("permission offered a permanent grant: %+v", option)
			}
			if option.Kind == "allow_once" {
				grant = true
				if err := service.ResolveACPPermission(request.RequestID, request.PermissionID, option.ID); err != nil {
					t.Errorf("resolve permission: %v", err)
				}
			}
			if option.Kind == "reject_once" {
				deny = true
			}
		}
		if !grant || !deny {
			t.Errorf("missing grant/deny choices: %+v", request.Options)
		}
	})
	if err := service.StreamSessionQuestion("library", "", summary.SessionID, "needs permission", nil, "permission"); err != nil {
		t.Fatal(err)
	}
	if _, err := waitStreamResult(t, events, "permission"); err != nil {
		t.Fatal(err)
	}
	if !seen {
		t.Fatal("permission request was not surfaced")
	}
	entries := readACPTestLog(t, logPath)
	found := false
	for _, entry := range entries {
		if entry["event"] == "permission" {
			found = true
			if entry["outcome"] != "selected" || entry["optionId"] != "allow-once" {
				t.Fatalf("unexpected permission outcome: %+v", entry)
			}
		}
	}
	if !found {
		t.Fatal("permission outcome was not delivered to the Agent")
	}
	service.ServiceShutdown()
}

func TestExternalPDFMCPCollectsStableSourcesAndLibraryHasNoTools(t *testing.T) {
	peer, bridge := buildACPTestBinaries(t)
	service := newACPTestService(t)
	service.acpBridgeCmd = bridge
	logPath := filepath.Join(t.TempDir(), "mcp.jsonl")
	profileID := saveACPTestAgent(t, service, peer, "mcp", logPath)
	bookPath := filepath.Join(t.TempDir(), "synthetic-book.pdf")
	if err := os.WriteFile(bookPath, []byte("synthetic PDF bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	summary, err := service.CreateSessionWithAgent("book", bookPath, "PDF chat", AgentChoice{Kind: "acp", ProfileID: profileID})
	if err != nil {
		t.Fatal(err)
	}
	events := captureEvents(service, func(name string, payload any) {
		if !strings.HasPrefix(name, "chat_pdf_tool_request:") {
			return
		}
		request, ok := payload.(map[string]any)
		if !ok {
			t.Errorf("unexpected PDF tool payload: %T", payload)
			return
		}
		toolName, _ := request["name"].(string)
		source := PDFSource{
			PDFRegion: PDFRegion{Page: 1, CoordinateSpace: "percent", Rects: [][4]float64{{10, 20, 30, 24}}},
			Text:      "alpha evidence",
		}
		if toolName == "read_pdf_page" {
			source.Text = "page one text"
		}
		service.SubmitPdfToolResult(PDFToolResult{
			RequestID: request["requestId"].(string), CallID: request["callId"].(string),
			DocumentID: request["documentId"].(string), Sources: []PDFSource{source},
		})
	})
	request := PDFQuestion{
		BookPath: bookPath, SessionID: summary.SessionID, RequestID: "mcp-turn",
		DocumentID: "doc-synthetic", Message: "find alpha", Tools: true,
	}
	if err := service.StreamPdfSessionQuestion(request); err != nil {
		t.Fatal(err)
	}
	answer, err := waitStreamResult(t, events, "mcp-turn")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(answer, "Mock ACP answer [S1]") {
		t.Fatalf("unexpected MCP answer: %q", answer)
	}
	detail, err := service.LoadSession("book", bookPath, summary.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Messages) != 2 || len(detail.Messages[1].PDFSources) < 2 {
		t.Fatalf("PDF sources were not saved: %+v", detail.Messages)
	}
	if detail.Messages[1].PDFSources[0].ID != "S1" || detail.Messages[1].PDFSources[1].ID != "S2" ||
		detail.Messages[1].PDFSources[0].Ref == "" {
		t.Fatalf("unexpected source inventory: %+v", detail.Messages[1].PDFSources)
	}
	entries := readACPTestLog(t, logPath)
	var toolNames, searchResult string
	for _, entry := range entries {
		switch entry["phase"] {
		case "tools":
			if names, ok := entry["names"].([]any); ok {
				for _, name := range names {
					toolNames += name.(string) + ","
				}
			}
		case "search":
			searchResult, _ = entry["result"].(string)
		case "session/new":
			if raw, _ := entry["mcpServersRaw"].(string); raw == "" || raw == "null" {
				t.Fatalf("book session did not send an MCP server array: %q", raw)
			}
		}
	}
	if toolNames != "search_pdf,read_pdf_page," {
		t.Fatalf("unexpected MCP tools: %q", toolNames)
	}
	if !strings.Contains(searchResult, "S1") {
		t.Fatalf("MCP tool result did not include a stable source ID: %q", searchResult)
	}
	if strings.Contains(searchResult, bookPath) {
		t.Fatal("MCP tool result exposed the book path")
	}

	// Library chats must not receive any PDF MCP server. Use a separate log so
	// the book session's non-empty server list does not confuse the assertion.
	libraryLog := filepath.Join(t.TempDir(), "library.jsonl")
	libraryProfile, err := service.SaveACPAgent(ACPSaveAgentInput{ACPAgentInput: ACPAgentInput{
		Name: "Synthetic library", Executable: peer,
		Args: []string{"--mode=basic", "--log=" + libraryLog},
	}})
	if err != nil {
		t.Fatal(err)
	}
	librarySummary, err := service.CreateSessionWithAgent("library", "", "Library chat",
		AgentChoice{Kind: "acp", ProfileID: libraryProfile.Agents[len(libraryProfile.Agents)-1].ID})
	if err != nil {
		t.Fatal(err)
	}
	events = captureEvents(service, nil)
	if err := service.StreamSessionQuestion("library", "", librarySummary.SessionID, "library question", nil, "library"); err != nil {
		t.Fatal(err)
	}
	if _, err := waitStreamResult(t, events, "library"); err != nil {
		t.Fatal(err)
	}
	for _, entry := range readACPTestLog(t, libraryLog) {
		if entry["event"] == "session/new" {
			if raw, _ := entry["mcpServersRaw"].(string); raw != "[]" {
				t.Fatalf("library session did not send an empty MCP array: %q", raw)
			}
		}
	}
	service.ServiceShutdown()
}

func TestPDFSourceInventoryRespectsPersistedCap(t *testing.T) {
	service := &ChatService{}
	bridge := &pdfMCPBridge{turns: map[string]*pdfMCPTurn{
		"turn": {
			requestID: "turn", tools: true, documentID: "doc",
			expires: time.Now().Add(time.Minute), locations: newPDFLocations("doc"),
			sources: make([]PDFSource, 63),
		},
	}}
	service.emitEvent = func(name string, payload any) bool {
		request := payload.(map[string]any)
		service.SubmitPdfToolResult(PDFToolResult{
			RequestID: request["requestId"].(string), CallID: request["callId"].(string),
			DocumentID: request["documentId"].(string),
			Sources: []PDFSource{
				{PDFRegion: PDFRegion{Page: 1}, Text: "one"},
				{PDFRegion: PDFRegion{Page: 2}, Text: "two"},
				{PDFRegion: PDFRegion{Page: 3}, Text: "three"},
			},
		})
		return false
	}
	text, err := service.runPDFMCPTool(context.Background(), bridge, "turn", "search_pdf", json.RawMessage(`{"query":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(text, `"S65"`) || !strings.Contains(text, `"S64"`) {
		t.Fatalf("emitted source ids exceeded the persisted inventory: %s", text)
	}
	turn := bridge.turns["turn"]
	if len(turn.sources) != 64 {
		t.Fatalf("persisted source count: %d", len(turn.sources))
	}
}

func TestACPPromptReflectsAllowedAndEncouragedPDFModes(t *testing.T) {
	request := PDFQuestion{DocumentID: "doc", Message: "question", Tools: true}
	allowed := acpPromptText("question", &request)
	if !strings.Contains(allowed, "优先依据已提供的摘录回答") || strings.Contains(allowed, proactivePDFInstruction) {
		t.Fatalf("allowed mode prompt is wrong: %q", allowed)
	}
	request.Proactive = true
	encouraged := acpPromptText("question", &request)
	if !strings.Contains(encouraged, proactivePDFInstruction) {
		t.Fatalf("encouraged mode prompt is wrong: %q", encouraged)
	}
	request.Tools = false
	disabled := acpPromptText("question", &request)
	if !strings.Contains(disabled, "当前未启用 PDF 工具") {
		t.Fatalf("disabled mode prompt is wrong: %q", disabled)
	}
}

func TestACPReaperDoesNotEvictActiveTurn(t *testing.T) {
	connection := &acpChatConnection{
		Key: "active", Active: true, LastUsed: time.Now().Add(-2 * acpConnectionIdle),
	}
	service := &ChatService{acpConnections: map[string]*acpChatConnection{"active": connection}}
	service.pruneACPConnectionsLocked(time.Now())
	if service.acpConnections["active"] != connection || !connection.Active {
		t.Fatal("reaper evicted an active turn")
	}
}

func TestACPServiceShutdownRejectsNewConnections(t *testing.T) {
	service := &ChatService{}
	if err := service.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}
	_, err := service.ensureACPConnectionLocked(context.Background(),
		&chatScopeMeta{ScopeType: chatScopeLibrary}, &storedChatSession{SessionID: "s"}, false)
	if !errors.Is(err, errACPClosed) {
		t.Fatalf("connection created after shutdown: %v", err)
	}
}

func TestCancelPendingPDFCallsReleasesTheBridge(t *testing.T) {
	service := &ChatService{}
	pending := &pdfPendingCall{documentID: "doc", result: make(chan PDFToolResult, 1)}
	service.pdfCalls.Store([2]string{"turn", "call"}, pending)
	service.cancelPendingPDFCalls("turn")
	select {
	case result := <-pending.result:
		if result.Error == "" || result.RequestID != "turn" || result.CallID != "call" || result.DocumentID != "doc" {
			t.Fatalf("unexpected cancellation result: %+v", result)
		}
	default:
		t.Fatal("pending PDF call was not released")
	}
	if _, ok := service.pdfCalls.Load([2]string{"turn", "call"}); ok {
		t.Fatal("pending PDF call was not removed")
	}
}

func TestACPCancelStopsPromptAndKeepsTranscript(t *testing.T) {
	peer, _ := buildACPTestBinaries(t)
	service := newACPTestService(t)
	logPath := filepath.Join(t.TempDir(), "cancel.jsonl")
	profileID := saveACPTestAgent(t, service, peer, "cancel", logPath)
	summary, err := service.CreateSessionWithAgent("library", "", "Cancel chat", AgentChoice{Kind: "acp", ProfileID: profileID})
	if err != nil {
		t.Fatal(err)
	}
	events := captureEvents(service, nil)
	if err := service.StreamSessionQuestion("library", "", summary.SessionID, "cancel me", nil, "cancel"); err != nil {
		t.Fatal(err)
	}
	waitForEvent(t, events, "chat_chunk:cancel")
	started := time.Now()
	if !service.CancelChatQuestion("cancel") {
		t.Fatal("cancel was rejected")
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("cancel took too long: %s", elapsed)
	}
	detail, err := service.LoadSession("library", "", summary.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Messages) != 0 {
		t.Fatalf("cancelled turn was saved: %+v", detail.Messages)
	}
	if !detail.Summary.Agent.Pinned {
		t.Fatal("agent was not pinned when the external prompt was dispatched and cancelled")
	}

	// A clean cancellation must keep the same ACP session usable.
	if err := service.StreamSessionQuestion("library", "", summary.SessionID, "cancel again", nil, "cancel-2"); err != nil {
		t.Fatal(err)
	}
	waitForEvent(t, events, "chat_chunk:cancel-2")
	if !service.CancelChatQuestion("cancel-2") {
		t.Fatal("second cancel was rejected")
	}
	newSessions := 0
	for _, entry := range readACPTestLog(t, logPath) {
		if entry["event"] == "session/new" {
			newSessions++
		}
	}
	if newSessions != 1 {
		t.Fatalf("clean cancellation replaced the ACP session: %d session/new calls", newSessions)
	}
	service.ServiceShutdown()
}
