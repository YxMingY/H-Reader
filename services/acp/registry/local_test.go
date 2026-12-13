package registry

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDetectLocalCodexNativeAndPlainCLI(t *testing.T) {
	binDir, _ := isolateLocalEnvironment(t)
	writeTestExecutable(t, filepath.Join(binDir, executableName("codex-acp")))
	writeTestExecutable(t, filepath.Join(binDir, executableName("codex")))

	discovery := DetectLocal("codex-acp")
	if !discovery.Ready || len(discovery.ACP) != 1 || len(discovery.CLI) != 1 {
		t.Fatalf("unexpected Codex discovery: %+v", discovery)
	}
	if discovery.ACP[0].Source != "PATH" || discovery.ACP[0].Args == nil {
		t.Fatalf("unexpected ACP candidate: %+v", discovery.ACP[0])
	}
	if !discovery.Found {
		t.Fatal("CLI was not reported as found")
	}
}

func TestDetectLocalCodexCLIWithoutAdapter(t *testing.T) {
	binDir, _ := isolateLocalEnvironment(t)
	writeTestExecutable(t, filepath.Join(binDir, executableName("codex")))

	discovery := DetectLocal("codex-acp")
	if discovery.Ready || len(discovery.CLI) != 1 {
		t.Fatalf("plain Codex CLI should not be ACP-ready: %+v", discovery)
	}
	if !strings.Contains(discovery.Message, "需要 ACP 适配器") {
		t.Fatalf("missing adapter guidance: %s", discovery.Message)
	}
	if !strings.Contains(discovery.NextStep, "适配器") {
		t.Fatalf("missing next step: %q", discovery.NextStep)
	}
}

func TestDetectLocalCodexCommandShimIsNotACPEntry(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows command shims only exist on Windows")
	}
	binDir, _ := isolateLocalEnvironment(t)
	if err := os.WriteFile(filepath.Join(binDir, "codex-acp.cmd"), []byte("@echo off\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	discovery := DetectLocal("codex-acp")
	for _, candidate := range discovery.ACP {
		if strings.EqualFold(filepath.Ext(candidate.Executable), ".cmd") {
			t.Fatalf("a .cmd shim was treated as an ACP executable: %+v", candidate)
		}
	}
	if discovery.Ready {
		t.Fatalf("a .cmd shim made Codex ACP ready: %+v", discovery)
	}
}

func TestDetectLocalCodexNPMAdapter(t *testing.T) {
	binDir, prefix := isolateLocalEnvironment(t)
	node := filepath.Join(binDir, executableName("node"))
	writeTestExecutable(t, node)
	entry := filepath.Join(prefix, "node_modules", "@agentclientprotocol", "codex-acp", "dist", "index.js")
	if err := os.MkdirAll(filepath.Dir(entry), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(entry, []byte("// synthetic"), 0o644); err != nil {
		t.Fatal(err)
	}

	discovery := DetectLocal("codex-acp")
	if !discovery.Ready || len(discovery.ACP) != 1 {
		t.Fatalf("npm adapter was not detected: %+v", discovery)
	}
	candidate := discovery.ACP[0]
	if candidate.Executable != node || len(candidate.Args) != 1 || filepath.Clean(candidate.Args[0]) != filepath.Clean(entry) {
		t.Fatalf("unexpected npm launch command: %+v", candidate)
	}
}

func TestDetectLocalOpenCodeNPMNativeBinary(t *testing.T) {
	_, prefix := isolateLocalEnvironment(t)
	binary := filepath.Join(prefix, "node_modules", "@opencode", "cli", "bin", executableName("opencode"))
	writeTestExecutable(t, binary)

	discovery := DetectLocal("opencode")
	if !discovery.Ready || len(discovery.ACP) != 1 {
		t.Fatalf("OpenCode npm binary was not detected: %+v", discovery)
	}
	candidate := discovery.ACP[0]
	if filepath.Clean(candidate.Executable) != filepath.Clean(binary) ||
		len(candidate.Args) != 1 || candidate.Args[0] != "acp" {
		t.Fatalf("unexpected OpenCode launch command: %+v", candidate)
	}
}

func TestDetectLocalOpenCodeCommandShimHasNativeHint(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows command shims only exist on Windows")
	}
	binDir, _ := isolateLocalEnvironment(t)
	if err := os.WriteFile(filepath.Join(binDir, "opencode.cmd"), []byte("@echo off\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	discovery := DetectLocal("opencode")
	if discovery.Ready || len(discovery.ACP) != 0 || len(discovery.CLI) != 1 {
		t.Fatalf("unexpected OpenCode shim discovery: %+v", discovery)
	}
	if !strings.Contains(discovery.Message, "原生") {
		t.Fatalf("missing native binary hint: %q", discovery.Message)
	}
	if !strings.Contains(discovery.NextStep, "原生") {
		t.Fatalf("missing next step: %q", discovery.NextStep)
	}
}

func TestFindNodeRuntimeFindsBundledNPMCLI(t *testing.T) {
	binDir, _ := isolateLocalEnvironment(t)
	node := filepath.Join(binDir, executableName("node"))
	writeTestExecutable(t, node)
	npm := filepath.Join(binDir, "node_modules", "npm", "bin", "npm-cli.js")
	if err := os.MkdirAll(filepath.Dir(npm), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(npm, []byte("// synthetic npm"), 0o644); err != nil {
		t.Fatal(err)
	}

	runtime, ok := FindNodeRuntime()
	if !ok || filepath.Clean(runtime.Node) != filepath.Clean(node) || filepath.Clean(runtime.NPM) != filepath.Clean(npm) {
		t.Fatalf("unexpected Node runtime: %+v, %v", runtime, ok)
	}
}

func isolateLocalEnvironment(t *testing.T) (binDir, prefix string) {
	t.Helper()
	root := t.TempDir()
	binDir = filepath.Join(root, "bin")
	prefix = filepath.Join(root, "npm-prefix")
	for _, dir := range []string{binDir, prefix} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", binDir)
	t.Setenv("PATHEXT", ".EXE;.CMD;.BAT")
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("USERPROFILE", filepath.Join(root, "home"))
	t.Setenv("APPDATA", filepath.Join(root, "appdata"))
	t.Setenv("LOCALAPPDATA", filepath.Join(root, "localappdata"))
	t.Setenv("ProgramFiles", filepath.Join(root, "program-files"))
	t.Setenv("ProgramFiles(x86)", filepath.Join(root, "program-files-x86"))
	t.Setenv("npm_config_prefix", prefix)
	t.Setenv("NPM_CONFIG_PREFIX", prefix)
	if err := os.MkdirAll(filepath.Join(root, "home"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	return binDir, prefix
}

func writeTestExecutable(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("synthetic executable"), 0o755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func executableName(base string) string {
	if runtime.GOOS == "windows" {
		return base + ".exe"
	}
	return base
}
