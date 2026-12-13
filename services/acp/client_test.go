package acp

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
)

var clientTestPeer struct {
	once sync.Once
	path string
	err  error
}

func buildClientTestPeer(t *testing.T) string {
	t.Helper()
	clientTestPeer.once.Do(func() {
		_, file, _, _ := runtime.Caller(0)
		root := filepath.Dir(filepath.Dir(filepath.Dir(file)))
		dir, err := os.MkdirTemp("", "hreader-acp-client-")
		if err != nil {
			clientTestPeer.err = err
			return
		}
		name := "peer"
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		clientTestPeer.path = filepath.Join(dir, name)
		cmd := exec.Command("go", "build", "-o", clientTestPeer.path, "./services/acp/testdata/peer")
		cmd.Dir = root
		cmd.Env = os.Environ()
		if output, err := cmd.CombinedOutput(); err != nil {
			clientTestPeer.err = &clientTestBuildError{err: err, output: string(output)}
		}
	})
	if clientTestPeer.err != nil {
		t.Fatal(clientTestPeer.err)
	}
	return clientTestPeer.path
}

type clientTestBuildError struct {
	err    error
	output string
}

func (e *clientTestBuildError) Error() string { return e.err.Error() + "\n" + e.output }

func startClientTestPeer(t *testing.T, mode, logPath string, handler func(context.Context, PermissionRequest) PermissionOutcome) *Client {
	t.Helper()
	client, err := Start(Options{
		Executable:   buildClientTestPeer(t),
		Args:         []string{"--mode=" + mode, "--log=" + logPath},
		Dir:          t.TempDir(),
		Env:          os.Environ(),
		OnPermission: handler,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	info, err := client.Initialize(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if info.ProtocolVersion != 1 {
		t.Fatalf("unexpected protocol version: %d", info.ProtocolVersion)
	}
	return client
}

func TestSessionSetupSendsEmptyMCPServersArrays(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "setup.jsonl")
	client := startClientTestPeer(t, "echo", logPath, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := client.NewSession(ctx, t.TempDir(), nil); err != nil {
		t.Fatal(err)
	}
	if err := client.ResumeSession(ctx, "sess_main", t.TempDir(), nil); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	var methods []string
	for scanner.Scan() {
		var entry struct {
			Method        string `json:"method"`
			MCPServersRaw string `json:"mcpServersRaw"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil {
			t.Fatal(err)
		}
		if entry.MCPServersRaw != "[]" {
			t.Fatalf("%s sent %q instead of []", entry.Method, entry.MCPServersRaw)
		}
		methods = append(methods, entry.Method)
	}
	if strings.Join(methods, ",") != "session/new,session/resume" {
		t.Fatalf("unexpected session setup methods: %v", methods)
	}
}

func TestUpdateHandlerReceivesSessionID(t *testing.T) {
	client := startClientTestPeer(t, "updates", filepath.Join(t.TempDir(), "updates.jsonl"), nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := client.NewSession(ctx, t.TempDir(), []MCPServer{}); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var ids []string
	client.SetUpdateHandler(func(sessionID string, update SessionUpdate) {
		mu.Lock()
		ids = append(ids, sessionID+":"+update.Content.Text)
		mu.Unlock()
	})
	if _, err := client.Prompt(ctx, "sess_main", []ContentBlock{{Type: "text", Text: "hello"}}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(ids, ",") != "sess_other:wrong session,sess_main:right session" {
		t.Fatalf("unexpected update session IDs: %v", ids)
	}
}

func TestClientWriteHonorsContextWhenPeerStopsReading(t *testing.T) {
	client := startClientTestPeer(t, "stop-reading", filepath.Join(t.TempDir(), "stop.jsonl"), nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := client.NewSession(ctx, t.TempDir(), []MCPServer{}); err != nil {
		t.Fatal(err)
	}
	writeCtx, writeCancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer writeCancel()
	started := time.Now()
	_, err := client.Prompt(writeCtx, "sess_main", []ContentBlock{{Type: "text", Text: strings.Repeat("x", 2<<20)}})
	if err == nil {
		t.Fatal("a prompt to a non-reading peer succeeded")
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("write blocked past its context: %s", elapsed)
	}
	if !strings.Contains(err.Error(), "context") && !strings.Contains(err.Error(), "关闭") && !strings.Contains(err.Error(), "退") {
		t.Fatalf("unexpected write error: %v", err)
	}
}

func TestClientReportsUnacknowledgedCancel(t *testing.T) {
	oldGrace := cancelGrace
	cancelGrace = 200 * time.Millisecond
	defer func() { cancelGrace = oldGrace }()

	client := startClientTestPeer(t, "ignore-cancel", filepath.Join(t.TempDir(), "cancel.jsonl"), nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := client.NewSession(ctx, t.TempDir(), []MCPServer{}); err != nil {
		t.Fatal(err)
	}
	promptCtx, promptCancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer promptCancel()
	_, err := client.Prompt(promptCtx, "sess_main", []ContentBlock{{Type: "text", Text: "hang"}})
	if !errors.Is(err, ErrCancelNotAcknowledged) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unexpected cancel result: %v", err)
	}
}

func TestClientEOFCancelsPermissionHandler(t *testing.T) {
	handlerDone := make(chan PermissionOutcome, 1)
	client := startClientTestPeer(t, "permission-exit", filepath.Join(t.TempDir(), "permission.jsonl"),
		func(ctx context.Context, request PermissionRequest) PermissionOutcome {
			<-ctx.Done()
			handlerDone <- CancelledPermission()
			return CancelledPermission()
		})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := client.NewSession(ctx, t.TempDir(), []MCPServer{}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Prompt(ctx, "sess_main", []ContentBlock{{Type: "text", Text: "hello"}}); err == nil {
		t.Fatal("prompt succeeded after the peer exited")
	}
	select {
	case outcome := <-handlerDone:
		if outcome.Outcome != "cancelled" {
			t.Fatalf("unexpected permission outcome: %+v", outcome)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("permission handler was not cancelled on EOF")
	}
}
