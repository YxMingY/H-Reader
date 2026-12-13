package chat

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"hreader/llmkit"
	"hreader/services/acp/registry"
	"hreader/services/config"
)

func TestACPRegistryInstallLaunchUpdateAndRemove(t *testing.T) {
	peer, _ := buildACPTestBinaries(t)
	logPath := filepath.Join(t.TempDir(), "registry-peer.jsonl")
	archive, sha := zipTestBinary(t, peer)
	binaryName := filepath.Base(peer)

	var indexMu sync.Mutex
	var indexJSON []byte

	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/registry.json":
			indexMu.Lock()
			data := append([]byte(nil), indexJSON...)
			indexMu.Unlock()
			response.Header().Set("Content-Type", "application/json")
			_, _ = response.Write(data)
		case "/peer.zip":
			_, _ = response.Write(archive)
		default:
			http.NotFound(response, request)
		}
	}))
	defer server.Close()

	service := newACPTestService(t)
	storeRoot := t.TempDir()
	service.acpRegistry = registry.NewStore(storeRoot,
		registry.WithIndexURL(server.URL+"/registry.json"),
		registry.WithHTTPClient(server.Client()),
	)

	writeRegistryIndex := func(version string) {
		data, err := json.Marshal(registry.Index{Version: "1.0.0", Agents: []registry.Agent{{
			ID: "codex-acp", Name: "Codex", Version: version,
			Distribution: registry.Distribution{Binary: map[string]registry.BinaryTarget{
				registry.PlatformKey(): {
					Archive: server.URL + "/peer.zip", SHA256: sha,
					Cmd:  "./" + binaryName,
					Args: []string{"--mode=basic", "--log=" + logPath},
				},
			}},
		}}})
		if err != nil {
			t.Fatal(err)
		}
		indexMu.Lock()
		indexJSON = data
		indexMu.Unlock()
	}
	writeRegistryIndex("9.9.9")

	settings, err := service.InstallACPAgent("codex-acp")
	if err != nil {
		t.Fatal(err)
	}
	if len(settings.Agents) != 1 {
		t.Fatalf("unexpected settings: %+v", settings)
	}
	agent := settings.Agents[0]
	if agent.Source != "registry" || agent.RegistryID != "codex-acp" || agent.Version != "9.9.9" || agent.Status != "ready" {
		t.Fatalf("unexpected installed agent: %+v", agent)
	}
	if agent.Executable == "" || !strings.HasSuffix(strings.ToLower(agent.Executable), strings.ToLower(binaryName)) {
		t.Fatalf("unexpected resolved executable: %+v", agent)
	}

	// A managed version whose files disappeared must be repairable from the
	// catalog card instead of forcing remove-then-install.
	if err := os.RemoveAll(filepath.Join(storeRoot, "agents", "codex-acp", "9.9.9")); err != nil {
		t.Fatal(err)
	}
	catalog, err := service.ListACPRegistry()
	if err != nil {
		t.Fatal(err)
	}
	var codexItem *ACPCatalogAgentView
	for index := range catalog.Agents {
		if catalog.Agents[index].ID == "codex-acp" {
			codexItem = &catalog.Agents[index]
			break
		}
	}
	if codexItem == nil || !codexItem.Installed || codexItem.InstalledReady {
		t.Fatalf("broken managed install was not reported: %+v", codexItem)
	}
	settings, err = service.InstallACPAgent("codex-acp")
	if err != nil {
		t.Fatalf("reinstall failed: %v", err)
	}
	if settings.Agents[0].Status != "ready" {
		t.Fatalf("reinstalled agent is not ready: %+v", settings.Agents[0])
	}

	result, err := service.TestACPSavedAgent(agent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if result.ProtocolVersion != 1 || result.AgentName != "Synthetic ACP" {
		t.Fatalf("unexpected handshake: %+v", result)
	}

	summary, err := service.CreateSessionWithAgent("library", "", "Registry chat", AgentChoice{Kind: "acp", ProfileID: agent.ID})
	if err != nil {
		t.Fatal(err)
	}
	events := captureEvents(service, nil)
	if err := service.StreamSessionQuestion("library", "", summary.SessionID, "synthetic registry question", nil, "registry-turn"); err != nil {
		t.Fatal(err)
	}
	answer, err := waitStreamResult(t, events, "registry-turn")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(answer, "Mock ACP answer") {
		t.Fatalf("unexpected answer: %q", answer)
	}

	writeRegistryIndex("9.9.10")
	settings, err = service.UpdateACPAgent(agent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if settings.Agents[0].Version != "9.9.10" {
		t.Fatalf("version was not switched: %+v", settings.Agents[0])
	}
	if !settings.Agents[0].SessionReady {
		t.Fatalf("update cleared the running session readiness: %+v", settings.Agents[0])
	}
	if _, err := service.TestACPSavedAgent(agent.ID); err != nil {
		t.Fatalf("updated agent did not launch: %v", err)
	}
	if err := service.DeleteSession("library", "", summary.SessionID); err != nil {
		t.Fatalf("closing the old session failed: %v", err)
	}
	if _, err := service.SetDefaultACPProfile(agent.ID); err != nil {
		t.Fatal(err)
	}

	writeRegistryIndex("9.9.11")
	var removed bool
	var failedMessage string
	service.emitEvent = func(name string, payload any) bool {
		progress, ok := payload.(ACPInstallProgress)
		if name != "acp_install_progress" || !ok {
			return false
		}
		if progress.Phase == registry.PhaseVerify && !removed {
			removed = true
			if _, err := service.RemoveACPAgent(agent.ID); err != nil {
				t.Fatalf("remove during update: %v", err)
			}
		}
		if progress.Phase == "failed" {
			failedMessage = progress.Message
			if _, err := service.acpRegistry.Resolve("codex-acp", "9.9.11"); err == nil {
				t.Fatal("failed update left the new version usable")
			}
		}
		return true
	}
	if _, err := service.UpdateACPAgent(agent.ID); !removed || err == nil ||
		!strings.Contains(err.Error(), "不存在") || failedMessage != err.Error() {
		t.Fatalf("update after removal did not report the apply error: %v (progress: %q)", err, failedMessage)
	}
	if _, err := os.Stat(filepath.Join(storeRoot, "agents", "codex-acp", "9.9.11")); !os.IsNotExist(err) {
		t.Fatalf("new version was not rolled back: %v", err)
	}
	settings = service.GetACPSettings()
	if len(settings.Agents) != 0 || settings.DefaultAgent != "" {
		t.Fatalf("agent registration or default was not removed: %+v", settings)
	}
	newSession, err := service.CreateSession("library", "", "Built-in after removal")
	if err != nil {
		t.Fatal(err)
	}
	if newSession.Agent.Kind != "builtin" {
		t.Fatalf("new session did not fall back to built-in: %+v", newSession.Agent)
	}
	if _, err := service.TestACPSavedAgent(agent.ID); err == nil {
		t.Fatal("removed agent still launches")
	}
	if _, err := os.Stat(filepath.Join(storeRoot, "agents", "codex-acp", "9.9.10")); !os.IsNotExist(err) {
		t.Fatalf("managed files were not removed: %v", err)
	}
	service.ServiceShutdown()
}

func TestACPRegistryUpdateKeepsOldVersionForRunningSessions(t *testing.T) {
	peer, _ := buildACPTestBinaries(t)
	archive, sha := zipTestBinary(t, peer)
	binaryName := filepath.Base(peer)
	logPath := filepath.Join(t.TempDir(), "keep-peer.jsonl")

	var indexMu sync.Mutex
	var current []byte
	var archiveUnavailable atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/registry.json":
			indexMu.Lock()
			data := append([]byte(nil), current...)
			indexMu.Unlock()
			_, _ = response.Write(data)
		case "/peer.zip":
			if archiveUnavailable.Load() {
				http.Error(response, "synthetic outage", http.StatusBadGateway)
				return
			}
			_, _ = response.Write(archive)
		default:
			http.NotFound(response, request)
		}
	}))
	defer server.Close()
	setVersion := func(version string) {
		data, err := json.Marshal(registry.Index{Version: "1.0.0", Agents: []registry.Agent{{
			ID: "codex-acp", Name: "Codex", Version: version,
			Distribution: registry.Distribution{Binary: map[string]registry.BinaryTarget{
				registry.PlatformKey(): {
					Archive: server.URL + "/peer.zip", SHA256: sha,
					Cmd: "./" + binaryName, Args: []string{"--mode=basic", "--log=" + logPath},
				},
			}},
		}}})
		if err != nil {
			t.Fatal(err)
		}
		indexMu.Lock()
		current = data
		indexMu.Unlock()
	}
	setVersion("1.0.0")

	service := newACPTestService(t)
	storeRoot := t.TempDir()
	service.acpRegistry = registry.NewStore(storeRoot,
		registry.WithIndexURL(server.URL+"/registry.json"),
		registry.WithHTTPClient(server.Client()),
	)
	settings, err := service.InstallACPAgent("codex-acp")
	if err != nil {
		t.Fatal(err)
	}
	agentID := settings.Agents[0].ID
	setVersion("2.0.0")
	settings, err = service.UpdateACPAgent(agentID)
	if err != nil {
		t.Fatal(err)
	}
	if settings.Agents[0].Version != "2.0.0" {
		t.Fatalf("update did not activate: %+v", settings.Agents[0])
	}
	if _, err := os.Stat(filepath.Join(storeRoot, "agents", "codex-acp", "1.0.0")); err != nil {
		t.Fatalf("previous version was removed during update: %v", err)
	}

	// A failed update must keep the active version usable.
	setVersion("3.0.0")
	archiveUnavailable.Store(true)
	if _, err := service.UpdateACPAgent(agentID); err == nil {
		t.Fatal("update succeeded while the archive was unavailable")
	}
	settings = service.GetACPSettings()
	if settings.Agents[0].Version != "2.0.0" {
		t.Fatalf("failed update changed the active version: %+v", settings.Agents[0])
	}
	if _, err := service.TestACPSavedAgent(agentID); err != nil {
		t.Fatalf("active version became unusable after a failed update: %v", err)
	}
	if _, err := os.Stat(filepath.Join(storeRoot, "agents", "codex-acp", "3.0.0")); !os.IsNotExist(err) {
		t.Fatal("failed update left a partially activated version")
	}
	service.ServiceShutdown()
}

func TestACPRegistryRejectsDuplicateInstall(t *testing.T) {
	peer, _ := buildACPTestBinaries(t)
	archive, sha := zipTestBinary(t, peer)
	binaryName := filepath.Base(peer)
	requestStarted := make(chan struct{}, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseAll := func() { releaseOnce.Do(func() { close(release) }) }
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		requestStarted <- struct{}{}
		<-release
		_, _ = response.Write(archive)
	}))
	defer server.Close()
	defer releaseAll()

	service := newACPTestService(t)
	service.acpRegistry = registry.NewStore(t.TempDir())
	agent := registry.Agent{ID: "codex-acp", Name: "Codex", Version: "1.0.0"}
	target := registry.Target{Kind: registry.KindBinary, Binary: registry.BinaryTarget{
		Archive: server.URL + "/peer.zip", SHA256: sha,
		Cmd: "./" + binaryName, Args: []string{"--mode=basic"},
	}}
	firstDone := make(chan error, 1)
	ctx, done, err := service.beginACPOperation(agent.ID)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		defer done()
		_, err := service.runRegistryInstall(ctx, acpRegistryInstallPlan{
			store: service.acpRegistry, agent: agent, target: target,
		})
		firstDone <- err
	}()
	<-requestStarted
	if _, _, err := service.beginACPOperation(agent.ID); err == nil ||
		!strings.Contains(err.Error(), "正在安装") {
		t.Fatalf("duplicate install was not rejected: %v", err)
	}
	releaseAll()
	if err := <-firstDone; err != nil {
		t.Fatalf("first install failed: %v", err)
	}
	service.ServiceShutdown()
}

func TestACPInstallCancelDuringCatalogFetch(t *testing.T) {
	started := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		started <- struct{}{}
		<-request.Context().Done()
	}))
	defer server.Close()

	service := newACPTestService(t)
	service.acpRegistry = registry.NewStore(t.TempDir(),
		registry.WithIndexURL(server.URL), registry.WithHTTPClient(server.Client()))
	type outcome struct {
		settings ACPSettingsView
		err      error
	}
	results := make(chan outcome, 1)
	go func() {
		settings, err := service.InstallACPAgent("codex-acp")
		results <- outcome{settings: settings, err: err}
	}()
	<-started
	if err := service.CancelACPAgentInstall("codex-acp"); err != nil {
		t.Fatalf("cancel during catalog fetch failed: %v", err)
	}
	result := <-results
	if result.err == nil || !strings.Contains(result.err.Error(), "取消") {
		t.Fatalf("unexpected cancellation result: %v", result.err)
	}
	if agents := service.GetACPSettings().Agents; len(agents) != 0 {
		t.Fatalf("cancelled install published an agent: %+v", agents)
	}
	service.ServiceShutdown()
}

func TestACPCatalogMarksMissingChecksumInstallable(t *testing.T) {
	index := registry.Index{Version: "1.0.0", Agents: []registry.Agent{{
		ID: "unchecked", Name: "Unchecked", Version: "1.0.0",
		Distribution: registry.Distribution{Binary: map[string]registry.BinaryTarget{
			registry.PlatformKey(): {Archive: "https://example.test/agent.zip", Cmd: "./agent.exe"},
		}},
	}}}
	data, err := json.Marshal(index)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		_, _ = response.Write(data)
	}))
	defer server.Close()
	service := newACPTestService(t)
	service.acpRegistry = registry.NewStore(t.TempDir(),
		registry.WithIndexURL(server.URL), registry.WithHTTPClient(server.Client()))
	catalog, err := service.ListACPRegistry()
	if err != nil {
		t.Fatal(err)
	}
	if len(catalog.Agents) != 1 {
		t.Fatalf("unexpected catalog: %+v", catalog.Agents)
	}
	entry := catalog.Agents[0]
	if !entry.Installable || entry.ChecksumAvailable {
		t.Fatalf("missing checksum should stay installable and be flagged: %+v", entry)
	}
	service.ServiceShutdown()
}

type deadlineTransport struct{}

func (deadlineTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, context.DeadlineExceeded
}

func TestACPInstallCatalogTimeoutIsNotCancellation(t *testing.T) {
	service := newACPTestService(t)
	service.acpRegistry = registry.NewStore(t.TempDir(),
		registry.WithHTTPClient(&http.Client{Transport: deadlineTransport{}}))
	events := captureEvents(service, nil)
	if _, err := service.InstallACPAgent("codex-acp"); err == nil ||
		!strings.Contains(err.Error(), "超时") || strings.Contains(err.Error(), "取消") {
		t.Fatalf("catalog timeout was misreported: %v", err)
	}
	event := waitForEvent(t, events, "acp_install_progress")
	progress, ok := event.(ACPInstallProgress)
	if !ok || progress.Phase != "failed" || !strings.Contains(progress.Message, "超时") {
		t.Fatalf("timeout did not publish a failed phase: %#v", event)
	}
	service.ServiceShutdown()
}

func TestACPSessionStatusAfterSuccessfulTurn(t *testing.T) {
	peer, _ := buildACPTestBinaries(t)
	service := newACPTestService(t)
	profileID := saveACPTestAgent(t, service, peer, "basic", filepath.Join(t.TempDir(), "status.jsonl"))
	if settings := service.GetACPSettings(); len(settings.Agents) != 1 || settings.Agents[0].SessionReady {
		t.Fatalf("session status started ready: %+v", settings.Agents)
	}
	summary, err := service.CreateSessionWithAgent("library", "", "Status chat", AgentChoice{Kind: "acp", ProfileID: profileID})
	if err != nil {
		t.Fatal(err)
	}
	events := captureEvents(service, nil)
	if err := service.StreamSessionQuestion("library", "", summary.SessionID, "status question", nil, "status-turn"); err != nil {
		t.Fatal(err)
	}
	if _, err := waitStreamResult(t, events, "status-turn"); err != nil {
		t.Fatal(err)
	}
	settings := service.GetACPSettings()
	if len(settings.Agents) != 1 || !settings.Agents[0].SessionReady {
		t.Fatalf("successful turn did not mark the session ready: %+v", settings.Agents)
	}
	service.ServiceShutdown()
}

func TestACPSessionStatusRemainsReadyAfterUserCancel(t *testing.T) {
	peer, _ := buildACPTestBinaries(t)
	service := newACPTestService(t)
	profileID := saveACPTestAgent(t, service, peer, "cancel", filepath.Join(t.TempDir(), "cancel-status.jsonl"))
	summary, err := service.CreateSessionWithAgent("library", "", "Cancel status", AgentChoice{Kind: "acp", ProfileID: profileID})
	if err != nil {
		t.Fatal(err)
	}
	events := captureEvents(service, nil)
	if err := service.StreamSessionQuestion("library", "", summary.SessionID, "cancel me", nil, "cancel-status"); err != nil {
		t.Fatal(err)
	}
	waitForEvent(t, events, "chat_chunk:cancel-status")
	if !service.CancelChatQuestion("cancel-status") {
		t.Fatal("cancel was rejected")
	}
	settings := service.GetACPSettings()
	if len(settings.Agents) != 1 || !settings.Agents[0].SessionReady {
		t.Fatalf("user cancel cleared session readiness: %+v", settings.Agents)
	}
	service.ServiceShutdown()
}

func TestACPSaveLocalAgentPreservesSource(t *testing.T) {
	service := newACPTestService(t)
	if err := service.config.UpdateACPSettings(func(settings *config.ACPSettings) error {
		settings.Agents = []config.ACPAgentConfig{{
			ID: "local-agent", Name: "OpenCode", Source: config.ACPAgentSourceLocal,
			RegistryID: "opencode", Executable: "opencode", Args: []string{"acp"},
		}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	settings, err := service.SaveACPAgent(ACPSaveAgentInput{ACPAgentInput: ACPAgentInput{
		ID: "local-agent", Name: "OpenCode edited", Executable: "opencode-custom", Args: []string{"acp", "--verbose"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(settings.Agents) != 1 {
		t.Fatalf("unexpected agents: %+v", settings.Agents)
	}
	agent := settings.Agents[0]
	if agent.Source != "local" || agent.RegistryID != "opencode" {
		t.Fatalf("local source was lost: %+v", agent)
	}
	service.ServiceShutdown()
}

func TestACPSaveCustomAgentKeepsRegistryLink(t *testing.T) {
	service := newACPTestService(t)
	const registryID = "catalog-only-agent"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(registry.Index{Version: "1.0.0", Agents: []registry.Agent{
			{ID: registryID, Name: "Catalog Agent", Version: "1.0.0"},
		}})
	}))
	defer server.Close()
	service.acpRegistry = registry.NewStore(t.TempDir(), registry.WithIndexURL(server.URL))
	settings, err := service.SaveACPAgent(ACPSaveAgentInput{
		ACPAgentInput: ACPAgentInput{Name: "Catalog Agent", Executable: "catalog-agent"},
		RegistryID:    registryID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(settings.Agents) != 1 {
		t.Fatalf("unexpected agents: %+v", settings.Agents)
	}
	agent := settings.Agents[0]
	if agent.Source != "custom" || agent.RegistryID != registryID {
		t.Fatalf("custom registry link was not saved: %+v", agent)
	}
	settings, err = service.SaveACPAgent(ACPSaveAgentInput{ACPAgentInput: ACPAgentInput{
		ID: agent.ID, Name: agent.Name, Executable: agent.Executable,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if settings.Agents[0].RegistryID != registryID {
		t.Fatalf("custom registry link was lost on edit: %+v", settings.Agents[0])
	}
	_, err = service.SaveACPAgent(ACPSaveAgentInput{
		ACPAgentInput: ACPAgentInput{Name: "Unknown link", Executable: "unknown-agent"},
		RegistryID:    "unknown-agent",
	})
	if err == nil || !strings.Contains(err.Error(), "目录中没有此 Agent") {
		t.Fatalf("expected an unknown catalog entry error, got %v", err)
	}
	if agents := service.GetACPSettings().Agents; len(agents) != 1 {
		t.Fatalf("invalid link modified settings: %+v", agents)
	}
	service.ServiceShutdown()
}

func TestACPRemoveKeepsRunningSession(t *testing.T) {
	peer, _ := buildACPTestBinaries(t)
	service := newACPTestService(t)
	logPath := filepath.Join(t.TempDir(), "removed-agent.jsonl")
	profileID := saveACPTestAgent(t, service, peer, "basic", logPath)
	summary, err := service.CreateSessionWithAgent("library", "", "Removed agent chat", AgentChoice{Kind: "acp", ProfileID: profileID})
	if err != nil {
		t.Fatal(err)
	}
	events := captureEvents(service, nil)
	if err := service.StreamSessionQuestion("library", "", summary.SessionID, "first question", nil, "removed-first"); err != nil {
		t.Fatal(err)
	}
	if _, err := waitStreamResult(t, events, "removed-first"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.RemoveACPAgent(profileID); err != nil {
		t.Fatal(err)
	}
	events = captureEvents(service, nil)
	if err := service.StreamSessionQuestion("library", "", summary.SessionID, "second question", nil, "removed-second"); err != nil {
		t.Fatal(err)
	}
	answer, err := waitStreamResult(t, events, "removed-second")
	if err != nil {
		t.Fatalf("running session stopped after removing its settings entry: %v", err)
	}
	if !strings.Contains(answer, "Mock ACP answer") {
		t.Fatalf("unexpected answer after removal: %q", answer)
	}
	service.ServiceShutdown()
}

func TestACPConnectLocalAgentAndRemoveKeepsUserBinary(t *testing.T) {
	peer, _ := buildACPTestBinaries(t)
	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	localPeer := filepath.Join(binDir, filepath.Base(peer))
	if runtime.GOOS == "windows" {
		localPeer = filepath.Join(binDir, "codex-acp.exe")
	}
	copyTestFile(t, peer, localPeer)
	t.Setenv("PATH", binDir)
	t.Setenv("LOCALAPPDATA", filepath.Join(dir, "local"))
	t.Setenv("ProgramFiles", filepath.Join(dir, "program-files"))
	t.Setenv("ProgramFiles(x86)", filepath.Join(dir, "program-files-x86"))
	t.Setenv("npm_config_prefix", filepath.Join(dir, "empty-prefix"))
	t.Setenv("NPM_CONFIG_PREFIX", filepath.Join(dir, "empty-prefix"))

	service := newACPTestService(t)
	settings, err := service.ConnectACPLocalAgent("codex-acp")
	if err != nil {
		t.Fatal(err)
	}
	if len(settings.Agents) != 1 {
		t.Fatalf("unexpected agents: %+v", settings.Agents)
	}
	agent := settings.Agents[0]
	if agent.Source != "local" || agent.RegistryID != "codex-acp" || agent.Executable != localPeer || agent.Status != "ready" {
		t.Fatalf("unexpected local agent: %+v", agent)
	}
	result, err := service.TestACPSavedAgent(agent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if result.ProtocolVersion != 1 {
		t.Fatalf("unexpected handshake: %+v", result)
	}
	if _, err := service.RemoveACPAgent(agent.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(localPeer); err != nil {
		t.Fatalf("removing a local entry deleted the user's binary: %v", err)
	}
	service.ServiceShutdown()
}

func TestACPConnectLocalRequiresAdapter(t *testing.T) {
	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cliName := "codex"
	if runtime.GOOS == "windows" {
		cliName = "codex.exe"
	}
	if err := os.WriteFile(filepath.Join(binDir, cliName), []byte("cli"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)
	t.Setenv("LOCALAPPDATA", filepath.Join(dir, "local"))
	t.Setenv("ProgramFiles", filepath.Join(dir, "program-files"))
	t.Setenv("ProgramFiles(x86)", filepath.Join(dir, "program-files-x86"))
	t.Setenv("npm_config_prefix", filepath.Join(dir, "empty-prefix"))
	t.Setenv("NPM_CONFIG_PREFIX", filepath.Join(dir, "empty-prefix"))

	service := newACPTestService(t)
	discovery := registry.DetectLocal("codex-acp")
	if discovery.Ready || len(discovery.CLI) == 0 || !strings.Contains(discovery.Message, "需要 ACP 适配器") {
		t.Fatalf("plain CLI was not reported correctly: %+v", discovery)
	}
	if _, err := service.ConnectACPLocalAgent("codex-acp"); err == nil {
		t.Fatal("connecting a plain CLI succeeded")
	}
	service.ServiceShutdown()
}

func TestRealLocalAgentConnect(t *testing.T) {
	registryID := os.Getenv("HREADER_QA_ACP_LOCAL_CONNECT")
	if registryID == "" {
		t.Skip("set HREADER_QA_ACP_LOCAL_CONNECT=codex-acp or opencode to connect and handshake a local agent")
	}
	service := newACPTestService(t)
	if prefix := os.Getenv("HREADER_QA_ACP_NPM_PREFIX"); prefix != "" {
		t.Setenv("npm_config_prefix", prefix)
	}
	settings, err := service.ConnectACPLocalAgent(registryID)
	if err != nil {
		t.Fatal(err)
	}
	if len(settings.Agents) != 1 || settings.Agents[0].Source != "local" {
		t.Fatalf("unexpected local settings: %+v", settings)
	}
	result, err := service.TestACPSavedAgent(settings.Agents[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("local handshake %s v%d methods=%v images=%v load=%v resume=%v path=%s", result.AgentName, result.ProtocolVersion, result.AuthMethods, result.SupportsImages, result.SupportsLoad, result.SupportsResume, settings.Agents[0].Executable)
	service.ServiceShutdown()
}

func TestRealRegistryAgentHandshake(t *testing.T) {
	registryID := os.Getenv("HREADER_QA_ACP_REGISTRY")
	if registryID == "" {
		t.Skip("set HREADER_QA_ACP_REGISTRY=codex-acp or opencode to install and handshake a real agent")
	}
	service := newACPTestService(t)
	settings, err := service.InstallACPAgent(registryID)
	if err != nil {
		t.Fatal(err)
	}
	if len(settings.Agents) != 1 {
		t.Fatalf("unexpected installed settings: %+v", settings)
	}
	agent := settings.Agents[0]
	if agent.Status != "ready" || agent.Executable == "" {
		t.Fatalf("installed agent is not ready: %+v", agent)
	}
	result, err := service.TestACPSavedAgent(agent.ID)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("handshake %s v%d methods=%v", result.AgentName, result.ProtocolVersion, result.AuthMethods)
	service.ServiceShutdown()
}

func TestRealOpenCodePrompt(t *testing.T) {
	if os.Getenv("HREADER_QA_OPENCODE_PROMPT") != "1" {
		t.Skip("set HREADER_QA_OPENCODE_PROMPT=1 to send a real prompt through local OpenCode ACP")
	}
	service, agentID := newRealOpenCodeService(t)
	capabilities, err := service.TestACPSavedAgent(agentID)
	if err != nil {
		t.Fatalf("OpenCode handshake failed: %v", err)
	}
	t.Logf("OpenCode capabilities: images=%v load=%v resume=%v auth=%v",
		capabilities.SupportsImages, capabilities.SupportsLoad, capabilities.SupportsResume, capabilities.AuthMethods)

	summary, err := service.CreateSessionWithAgent("library", "", "OpenCode real prompt", AgentChoice{Kind: "acp", ProfileID: agentID})
	if err != nil {
		t.Fatal(err)
	}
	events := captureEvents(service, nil)
	if err := service.StreamSessionQuestion("library", "", summary.SessionID,
		"请只回复一句话：OpenCode ACP 链路成功。不要使用任何工具。", nil, "opencode-real"); err != nil {
		t.Fatal(err)
	}
	answer, chunks, err := waitRealStreamResult(t, events, "opencode-real", 8*time.Minute)
	if err != nil {
		t.Fatalf("OpenCode ACP prompt failed: %v", err)
	}
	if strings.TrimSpace(answer) == "" {
		t.Fatal("OpenCode returned an empty answer")
	}
	t.Logf("OpenCode answer (%d chunks): %s", chunks, answer)

	// A second turn must reuse the live ACP session and see the first answer.
	events = captureEvents(service, nil)
	if err := service.StreamSessionQuestion("library", "", summary.SessionID,
		"请只回复你上一句回答的原文，不要添加其他内容。", nil, "opencode-followup"); err != nil {
		t.Fatal(err)
	}
	followup, followupChunks, err := waitRealStreamResult(t, events, "opencode-followup", 8*time.Minute)
	if err != nil {
		t.Fatalf("OpenCode follow-up failed: %v", err)
	}
	t.Logf("OpenCode follow-up (%d chunks): %s", followupChunks, followup)
	if !strings.Contains(followup, "链路成功") {
		t.Fatalf("OpenCode did not retain the previous turn: %q", followup)
	}

	detail, err := service.LoadSession("library", "", summary.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Messages) != 4 || !detail.Summary.Agent.Pinned {
		t.Fatalf("local transcript was not saved: %+v", detail.Summary)
	}
	service.ServiceShutdown()

	// Restarting H-Reader must restore the saved ACP session.
	cfg, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	restarted := newChatService(cfg, llmkit.NewClient)
	events = captureEvents(restarted, nil)
	if err := restarted.StreamSessionQuestion("library", "", summary.SessionID,
		"继续这个会话：请只回复“恢复成功”。", nil, "opencode-resume"); err != nil {
		t.Fatal(err)
	}
	resumed, resumedChunks, err := waitRealStreamResult(t, events, "opencode-resume", 8*time.Minute)
	if err != nil {
		t.Fatalf("OpenCode session resume failed: %v", err)
	}
	t.Logf("OpenCode resumed (%d chunks): %s", resumedChunks, resumed)
	if strings.TrimSpace(resumed) == "" {
		t.Fatal("OpenCode returned an empty answer after resume")
	}
	restarted.ServiceShutdown()
}

func TestRealOpenCodeCancelAndContinue(t *testing.T) {
	if os.Getenv("HREADER_QA_OPENCODE_PROMPT") != "1" {
		t.Skip("set HREADER_QA_OPENCODE_PROMPT=1 to exercise real OpenCode cancellation")
	}
	service, agentID := newRealOpenCodeService(t)
	summary, err := service.CreateSessionWithAgent("library", "", "OpenCode cancel", AgentChoice{Kind: "acp", ProfileID: agentID})
	if err != nil {
		t.Fatal(err)
	}
	events := captureEvents(service, nil)
	if err := service.StreamSessionQuestion("library", "", summary.SessionID,
		"请写一篇至少 3000 字的技术文章，分很多段，尽量长时间输出。不要使用工具。", nil, "opencode-cancel"); err != nil {
		t.Fatal(err)
	}
	waitRealEvent(t, events, "chat_chunk:opencode-cancel", 5*time.Minute)
	started := time.Now()
	if !service.CancelChatQuestion("opencode-cancel") {
		t.Fatal("OpenCode cancel was rejected")
	}
	elapsed := time.Since(started)
	t.Logf("OpenCode cancel completed in %s", elapsed)
	if elapsed > 20*time.Second {
		t.Fatalf("OpenCode cancel took too long: %s", elapsed)
	}
	detail, err := service.LoadSession("library", "", summary.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Messages) != 0 {
		t.Fatalf("cancelled OpenCode turn was saved: %+v", detail.Messages)
	}

	// The same session must remain usable after cancellation.
	events = captureEvents(service, nil)
	if err := service.StreamSessionQuestion("library", "", summary.SessionID,
		"取消已完成。请只回复：继续成功。", nil, "opencode-after-cancel"); err != nil {
		t.Fatal(err)
	}
	answer, _, err := waitRealStreamResult(t, events, "opencode-after-cancel", 8*time.Minute)
	if err != nil {
		t.Fatalf("OpenCode session was unusable after cancel: %v", err)
	}
	t.Logf("OpenCode after cancel: %s", answer)
	service.ServiceShutdown()
}

func TestRealOpenCodePDFTools(t *testing.T) {
	if os.Getenv("HREADER_QA_OPENCODE_PDF") != "1" {
		t.Skip("set HREADER_QA_OPENCODE_PDF=1 to exercise real OpenCode PDF tools")
	}
	_, bridge := buildACPTestBinaries(t)
	service, agentID := newRealOpenCodeService(t)
	service.acpBridgeCmd = bridge
	bookPath := filepath.Join(t.TempDir(), "opencode-qa.pdf")
	if err := os.WriteFile(bookPath, []byte("synthetic PDF bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	summary, err := service.CreateSessionWithAgent("book", bookPath, "OpenCode PDF tools", AgentChoice{Kind: "acp", ProfileID: agentID})
	if err != nil {
		t.Fatal(err)
	}
	toolRequested := false
	events := captureEvents(service, func(name string, payload any) {
		if !strings.HasPrefix(name, "chat_pdf_tool_request:") {
			return
		}
		toolRequested = true
		request, ok := payload.(map[string]any)
		if !ok {
			t.Errorf("unexpected PDF tool payload: %T", payload)
			return
		}
		toolName, _ := request["name"].(string)
		t.Logf("OpenCode requested PDF tool: %s", toolName)
		source := PDFSource{
			PDFRegion: PDFRegion{Page: 1, CoordinateSpace: "percent", Rects: [][4]float64{{10, 20, 30, 24}}},
			Text:      "alpha evidence on page one",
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
		BookPath: bookPath, SessionID: summary.SessionID, RequestID: "opencode-pdf",
		DocumentID: "doc-opencode-qa",
		Message:    "请先调用 hreader_pdf 服务的 search_pdf 工具，查询词为 alpha；拿到结果后只回复一句话总结。必须实际调用工具。",
		Tools:      true,
	}
	if err := service.StreamPdfSessionQuestion(request); err != nil {
		t.Fatal(err)
	}
	answer, _, err := waitRealStreamResult(t, events, "opencode-pdf", 8*time.Minute)
	if err != nil {
		t.Fatalf("OpenCode PDF tool turn failed: %v", err)
	}
	t.Logf("OpenCode PDF answer: %s", answer)
	if !toolRequested {
		t.Fatalf("OpenCode answered without calling a PDF tool: %q", answer)
	}
	detail, err := service.LoadSession("book", bookPath, summary.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Messages) != 2 || len(detail.Messages[1].PDFSources) == 0 {
		t.Fatalf("PDF sources were not saved: %+v", detail.Messages)
	}
	service.ServiceShutdown()
}

func newRealOpenCodeService(t *testing.T) (*ChatService, string) {
	t.Helper()
	realHome := os.Getenv("HOME")
	realProfile := os.Getenv("USERPROFILE")
	realXDGData := os.Getenv("XDG_DATA_HOME")
	realNPM := filepath.Join(os.Getenv("APPDATA"), "npm")

	service := newACPTestService(t)
	// Keep the isolated APPDATA for H-Reader's config and ACP install root, but
	// let the real OpenCode process find the user's existing login and data.
	t.Setenv("HOME", realHome)
	t.Setenv("USERPROFILE", realProfile)
	if realXDGData != "" {
		t.Setenv("XDG_DATA_HOME", realXDGData)
	}
	t.Setenv("npm_config_prefix", realNPM)

	settings, err := service.ConnectACPLocalAgent("opencode")
	if err != nil {
		t.Fatal(err)
	}
	if len(settings.Agents) != 1 {
		t.Fatalf("unexpected settings: %+v", settings)
	}
	return service, settings.Agents[0].ID
}

func waitRealEvent(t *testing.T, events <-chan capturedEvent, name string, timeout time.Duration) {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case event := <-events:
			if event.name == name {
				return
			}
		case <-timer.C:
			t.Fatalf("timed out waiting for %s", name)
		}
	}
}

func waitRealStreamResult(t *testing.T, events <-chan capturedEvent, requestID string, timeout time.Duration) (string, int, error) {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	chunks := 0
	for {
		select {
		case event := <-events:
			switch event.name {
			case "chat_chunk:" + requestID:
				if chunk, ok := event.data.(streamChunk); ok && chunk.Text != "" {
					chunks++
				}
			case "chat_done:" + requestID:
				text, _ := event.data.(string)
				return text, chunks, nil
			case "chat_stream_error:" + requestID:
				text, _ := event.data.(string)
				return "", chunks, errors.New(text)
			}
		case <-timer.C:
			return "", chunks, errors.New("timed out waiting for OpenCode answer")
		}
	}
}

func zipTestBinary(t *testing.T, binaryPath string) ([]byte, string) {
	t.Helper()
	data, err := os.ReadFile(binaryPath)
	if err != nil {
		t.Fatal(err)
	}
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	header := &zip.FileHeader{Name: filepath.Base(binaryPath), Method: zip.Deflate}
	header.SetMode(0o755)
	file, err := writer.CreateHeader(header)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(buffer.Bytes())
	return buffer.Bytes(), hex.EncodeToString(hash[:])
}

func copyTestFile(t *testing.T, source, target string) {
	t.Helper()
	data, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, data, 0o755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(target, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}
