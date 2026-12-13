package registry

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const sampleIndex = `{
  "version": "1.0.0",
  "agents": [
    {
      "id": "opencode",
      "name": "OpenCode",
      "version": "2.5.1",
      "description": "The open source coding agent",
      "repository": "https://github.com/anomalyco/opencode",
      "license": "MIT",
      "distribution": {
        "binary": {
          "windows-x86_64": {
            "archive": "https://example.test/opencode.zip",
            "cmd": "./opencode.exe",
            "args": ["acp"],
            "sha256": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
          },
          "darwin-aarch64": {
            "archive": "https://example.test/opencode-darwin.zip",
            "cmd": "./opencode",
            "args": ["acp"],
            "sha256": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
          }
        }
      }
    },
    {
      "id": "codex-acp",
      "name": "Codex",
      "version": "2.14.1",
      "distribution": {
        "npx": {"package": "@agentclientprotocol/codex-acp@2.14.1"}
      }
    },
    {
      "id": "uvx-only",
      "name": "UVX Agent",
      "version": "1.2.3",
      "distribution": {
        "uvx": {"package": "uvx-agent==1.2.3"}
      }
    }
  ]
}`

func TestCatalogParsesStableIndexAndSelectsPlatformTargets(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "application/json")
		_, _ = response.Write([]byte(sampleIndex))
	}))
	defer server.Close()

	store := NewStore(t.TempDir(), WithIndexURL(server.URL), WithHTTPClient(server.Client()))
	catalog, err := store.LoadCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if catalog.Cached || len(catalog.Index.Agents) != 3 {
		t.Fatalf("unexpected catalog: %+v", catalog)
	}
	opencode, ok := catalog.Index.AgentByID("opencode")
	if !ok {
		t.Fatal("opencode missing")
	}
	target, ok := opencode.TargetFor("windows-x86_64")
	if !ok || target.Kind != KindBinary || target.Binary.Cmd != "./opencode.exe" || len(target.Binary.Args) != 1 {
		t.Fatalf("unexpected binary target: %+v", target)
	}
	codex, _ := catalog.Index.AgentByID("codex-acp")
	target, ok = codex.TargetFor("windows-x86_64")
	if !ok || target.Kind != KindNPX || target.NPX.Package != "@agentclientprotocol/codex-acp@2.14.1" {
		t.Fatalf("unexpected npm target: %+v", target)
	}
	uvx, _ := catalog.Index.AgentByID("uvx-only")
	target, ok = uvx.TargetFor("windows-x86_64")
	if !ok || target.Kind != KindUVX {
		t.Fatalf("unexpected uvx target: %+v", target)
	}
	if _, ok := opencode.TargetFor("linux-riscv64"); ok {
		t.Fatal("unknown platform received a target")
	}
	if opencode.HasBinaryFor("windows-x86_64") != true || opencode.HasBinaryFor("linux-x86_64") != false {
		t.Fatal("binary platform filter is wrong")
	}
}

func TestCatalogFallsBackToCacheWhenRefreshFails(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		_, _ = response.Write([]byte(sampleIndex))
	}))
	now := time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)
	store := NewStore(t.TempDir(),
		WithIndexURL(server.URL), WithHTTPClient(server.Client()),
		WithNow(func() time.Time { return now }),
	)
	if _, err := store.LoadCatalog(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok := store.CachedCatalog(); !ok {
		t.Fatal("index was not cached")
	}
	server.Close()
	now = now.Add(cacheMaxAge + time.Hour)
	catalog, err := store.LoadCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !catalog.Cached || catalog.Warning == "" || len(catalog.Index.Agents) != 3 {
		t.Fatalf("cache fallback was not used: %+v", catalog)
	}
}

func TestCatalogReportsFailureWithoutCache(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		http.Error(response, "nope", http.StatusBadGateway)
	}))
	defer server.Close()
	store := NewStore(t.TempDir(), WithIndexURL(server.URL), WithHTTPClient(server.Client()))
	if _, err := store.LoadCatalog(context.Background()); err == nil {
		t.Fatal("missing cache and failed index produced no error")
	}
}

func TestPlatformKeyFor(t *testing.T) {
	cases := []struct {
		goos, goarch string
		musl         bool
		want         string
	}{
		{"windows", "amd64", false, "windows-x86_64"},
		{"windows", "arm64", false, "windows-aarch64"},
		{"darwin", "arm64", false, "darwin-aarch64"},
		{"linux", "amd64", true, "linux-x86_64-musl"},
	}
	for _, test := range cases {
		if got := PlatformKeyFor(test.goos, test.goarch, test.musl); got != test.want {
			t.Fatalf("PlatformKeyFor(%s, %s, %v) = %s, want %s", test.goos, test.goarch, test.musl, got, test.want)
		}
	}
}

func TestBinaryInstallVerifiesAndActivates(t *testing.T) {
	name := "agent"
	if runtime.GOOS == "windows" {
		name = "agent.exe"
	}
	archive := makeTestZip(t, name, []byte("synthetic binary"), 0o755)
	checksum := sha256Hex(archive)
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		_, _ = response.Write(archive)
	}))
	defer server.Close()

	store := NewStore(t.TempDir())
	agent := Agent{ID: "demo", Name: "Demo", Version: "1.0.0"}
	target := Target{Kind: KindBinary, Binary: BinaryTarget{
		Archive: server.URL + "/demo.zip", SHA256: checksum,
		Cmd: "./" + name, Args: []string{"acp"},
	}}
	result, err := store.Install(context.Background(), agent, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Version != "1.0.0" || result.Executable == "" || len(result.Args) != 1 || result.Args[0] != "acp" {
		t.Fatalf("unexpected install result: %+v", result)
	}
	if info, err := os.Stat(result.Executable); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("installed executable is missing: %v", err)
	}
	resolved, err := store.Resolve("demo", "1.0.0")
	if err != nil || resolved.Executable != result.Executable {
		t.Fatalf("resolve mismatch: %+v, %v", resolved, err)
	}
	// A missing payload must be repairable by reinstalling the same version.
	if err := os.Remove(result.Executable); err != nil {
		t.Fatal(err)
	}
	repaired, err := store.Install(context.Background(), agent, target, nil)
	if err != nil {
		t.Fatalf("repair install failed: %v", err)
	}
	if info, err := os.Stat(repaired.Executable); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("repaired executable is missing: %v", err)
	}
	if err := store.RemoveVersion("demo", "1.0.0"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Resolve("demo", "1.0.0"); err == nil {
		t.Fatal("removed version still resolves")
	}
}

func TestBinaryInstallRejectsBadChecksumAndTraversal(t *testing.T) {
	name := "agent"
	if runtime.GOOS == "windows" {
		name = "agent.exe"
	}
	archive := makeTestZip(t, name, []byte("synthetic binary"), 0o755)
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		_, _ = response.Write(archive)
	}))
	defer server.Close()

	store := NewStore(t.TempDir())
	agent := Agent{ID: "demo", Name: "Demo", Version: "1.0.0"}
	_, err := store.Install(context.Background(), agent, Target{Kind: KindBinary, Binary: BinaryTarget{
		Archive: server.URL + "/demo.zip", SHA256: strings.Repeat("0", 64), Cmd: "./" + name,
	}}, nil)
	if err == nil || !strings.Contains(err.Error(), "校验失败") {
		t.Fatalf("bad checksum was accepted: %v", err)
	}
	if _, statErr := os.Stat(store.versionDir("demo", "1.0.0")); !os.IsNotExist(statErr) {
		t.Fatal("failed checksum left an activated version")
	}

	badArchive := makeTestZip(t, "../escape", []byte("bad"), 0o644)
	badServer := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		_, _ = response.Write(badArchive)
	}))
	defer badServer.Close()
	_, err = store.Install(context.Background(), agent, Target{Kind: KindBinary, Binary: BinaryTarget{
		Archive: badServer.URL + "/bad.zip", SHA256: sha256Hex(badArchive), Cmd: "./" + name,
	}}, nil)
	if err == nil || (!strings.Contains(err.Error(), "越界") && !strings.Contains(err.Error(), "无效路径")) {
		t.Fatalf("path traversal was accepted: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(store.Root(), "escape")); !os.IsNotExist(statErr) {
		t.Fatal("traversal entry escaped the installation directory")
	}
}

func TestBinaryInstallCancellationLeavesNoVersion(t *testing.T) {
	started := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Length", "1000000")
		_, _ = response.Write([]byte("partial"))
		if flusher, ok := response.(http.Flusher); ok {
			flusher.Flush()
		}
		started <- struct{}{}
		<-request.Context().Done()
	}))
	defer server.Close()

	name := "agent"
	if runtime.GOOS == "windows" {
		name = "agent.exe"
	}
	store := NewStore(t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-started
		cancel()
	}()
	_, err := store.Install(ctx, Agent{ID: "demo", Name: "Demo", Version: "1.0.0"},
		Target{Kind: KindBinary, Binary: BinaryTarget{
			Archive: server.URL + "/demo.zip", SHA256: strings.Repeat("a", 64), Cmd: "./" + name,
		}}, nil)
	if err == nil || !errors.Is(err, ErrInstallCancelled) {
		t.Fatalf("cancelled install did not report cancellation: %v", err)
	}
	if _, statErr := os.Stat(store.versionDir("demo", "1.0.0")); !os.IsNotExist(statErr) {
		t.Fatal("cancelled install left an activated version")
	}
}

func TestBinaryInstallWithoutChecksumIsMarkedUnverified(t *testing.T) {
	name := "agent"
	if runtime.GOOS == "windows" {
		name = "agent.exe"
	}
	archive := makeTestZip(t, name, []byte("synthetic binary"), 0o755)
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		_, _ = response.Write(archive)
	}))
	defer server.Close()

	store := NewStore(t.TempDir(), WithGitHubDigestResolver(func(context.Context, string) (string, bool) {
		return "", false
	}))
	result, err := store.Install(context.Background(), Agent{ID: "demo", Name: "Demo", Version: "1.0.0"},
		Target{Kind: KindBinary, Binary: BinaryTarget{Archive: server.URL + "/demo.zip", Cmd: "./" + name}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Unverified {
		t.Fatal("install without a checksum was not marked unverified")
	}
	resolved, err := store.Resolve("demo", "1.0.0")
	if err != nil || !resolved.Unverified {
		t.Fatalf("unverified state was not persisted: %+v, %v", resolved, err)
	}
}

func TestBinaryInstallUsesGitHubDigestWhenRegistryOmitsChecksum(t *testing.T) {
	name := "agent"
	if runtime.GOOS == "windows" {
		name = "agent.exe"
	}
	archive := makeTestZip(t, name, []byte("synthetic binary"), 0o755)
	expected := sha256Hex(archive)
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		_, _ = response.Write(archive)
	}))
	defer server.Close()

	store := NewStore(t.TempDir(), WithGitHubDigestResolver(func(context.Context, string) (string, bool) {
		return expected, true
	}))
	result, err := store.Install(context.Background(), Agent{ID: "demo", Name: "Demo", Version: "1.0.0"},
		Target{Kind: KindBinary, Binary: BinaryTarget{Archive: server.URL + "/demo.zip", Cmd: "./" + name}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Unverified {
		t.Fatal("install verified through GitHub digest was marked unverified")
	}

	badStore := NewStore(t.TempDir(), WithGitHubDigestResolver(func(context.Context, string) (string, bool) {
		return strings.Repeat("0", 64), true
	}))
	if _, err := badStore.Install(context.Background(), Agent{ID: "demo", Name: "Demo", Version: "1.0.0"},
		Target{Kind: KindBinary, Binary: BinaryTarget{Archive: server.URL + "/demo.zip", Cmd: "./" + name}}, nil); err == nil {
		t.Fatal("mismatched GitHub digest was accepted")
	}
}

func TestDefaultRootFromHandlesBlankDirectories(t *testing.T) {
	if _, err := defaultRootFrom(dirLookup{}, dirLookup{}); err == nil || strings.Contains(err.Error(), "<nil>") {
		t.Fatalf("blank directories produced an invalid error: %v", err)
	}
	cacheRoot, err := defaultRootFrom(dirLookup{}, dirLookup{path: filepath.Join("cache", "dir")})
	if err != nil || cacheRoot != filepath.Join("cache", "dir", "hreader", "acp") {
		t.Fatalf("cache fallback failed: %q, %v", cacheRoot, err)
	}
	configRoot, err := defaultRootFrom(dirLookup{path: filepath.Join("config", "dir")}, dirLookup{})
	if err != nil || configRoot != filepath.Join("config", "dir", "hreader", "acp") {
		t.Fatalf("config root failed: %q, %v", configRoot, err)
	}
}

func TestGitHubReleaseDigestLookup(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/repos/owner/repo/releases/tags/v1.0.0" {
			http.NotFound(response, request)
			return
		}
		response.Header().Set("Content-Type", "application/json")
		_, _ = response.Write([]byte(`{"assets":[{"name":"agent.zip","digest":"sha256:` + strings.Repeat("A", 64) + `"}]}`))
	}))
	defer server.Close()

	digest, ok := githubReleaseAssetSHA256(context.Background(), server.Client(), server.URL,
		"https://github.com/owner/repo/releases/download/v1.0.0/agent.zip")
	if !ok || digest != strings.Repeat("a", 64) {
		t.Fatalf("unexpected digest: %q, %v", digest, ok)
	}
	if _, ok := githubReleaseAssetSHA256(context.Background(), server.Client(), server.URL,
		"https://github.com/owner/repo/releases/download/v1.0.0/missing.zip"); ok {
		t.Fatal("missing asset received a digest")
	}
}

func TestStoreGitHubDigestUsesInjectedClient(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		_, _ = response.Write([]byte(`{"assets":[{"name":"agent.zip","digest":"sha256:` + strings.Repeat("b", 64) + `"}]}`))
	}))
	defer server.Close()
	store := NewStore(t.TempDir(), WithHTTPClient(server.Client()), WithGitHubAPIBase(server.URL))
	digest, ok := store.resolveGitHubDigest(context.Background(),
		"https://github.com/owner/repo/releases/download/v1.0.0/agent.zip")
	if !ok || digest != strings.Repeat("b", 64) {
		t.Fatalf("store did not use its injected client: %q, %v", digest, ok)
	}
}

func TestPackageEntryUsesSortedFallback(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{
		"main":"index.js",
		"bin":{"zeta":"z.js","alpha":"a.js"}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.js", "z.js", "index.js"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("// synthetic"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	entry, relative, err := packageEntry(dir, dir)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(entry) != "a.js" || relative != "a.js" {
		t.Fatalf("npm bin fallback was not deterministic: %q, %q", entry, relative)
	}
}

func TestNPXInstallResolvesPackageEntry(t *testing.T) {
	node := os.Args[0]
	store := NewStore(t.TempDir(),
		WithNodeResolver(func() (NodeRuntime, bool) {
			return NodeRuntime{Node: node, NPM: filepath.Join(t.TempDir(), "npm-cli.js")}, true
		}),
		WithPackageInstaller(func(ctx context.Context, filesDir, spec string) error {
			if spec != "@agentclientprotocol/codex-acp@2.14.1" {
				t.Fatalf("unexpected npm spec: %s", spec)
			}
			packageDir := filepath.Join(filesDir, "node_modules", "@agentclientprotocol", "codex-acp")
			if err := os.MkdirAll(filepath.Join(packageDir, "dist"), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(packageDir, "package.json"), []byte(`{
				"name":"@agentclientprotocol/codex-acp",
				"version":"2.14.1",
				"bin":{"codex-acp":"dist/index.js"}
			}`), 0o644); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(packageDir, "dist", "index.js"), []byte("// synthetic"), 0o644)
		}),
	)
	agent := Agent{ID: "codex-acp", Name: "Codex", Version: "2.14.1"}
	result, err := store.Install(context.Background(), agent, Target{
		Kind: KindNPX, NPX: NPXDistribution{Package: "@agentclientprotocol/codex-acp@2.14.1", Args: []string{"--acp"}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Executable != node || len(result.Args) != 2 ||
		!strings.HasSuffix(filepath.ToSlash(result.Args[0]), "node_modules/@agentclientprotocol/codex-acp/dist/index.js") ||
		result.Args[1] != "--acp" {
		t.Fatalf("unexpected npm launch command: %+v", result)
	}
}

func TestNPXInstallRejectsInvalidPackageSpec(t *testing.T) {
	store := NewStore(t.TempDir(), WithNodeResolver(func() (NodeRuntime, bool) {
		return NodeRuntime{Node: os.Args[0], NPM: "npm-cli.js"}, true
	}))
	_, err := store.Install(context.Background(), Agent{ID: "demo", Name: "Demo", Version: "1.0.0"},
		Target{Kind: KindNPX, NPX: NPXDistribution{Package: "demo; rm -rf /"}}, nil)
	if err == nil || !strings.Contains(err.Error(), "包名格式无效") {
		t.Fatalf("invalid package spec was accepted: %v", err)
	}
}

func TestInstallRealCodexACP(t *testing.T) {
	if os.Getenv("HREADER_QA_ACP_INSTALL") != "codex-acp" {
		t.Skip("set HREADER_QA_ACP_INSTALL=codex-acp to install the real Codex ACP npm package")
	}
	installRealRegistryAgent(t, "codex-acp")
}

func TestInstallRealOpenCode(t *testing.T) {
	if os.Getenv("HREADER_QA_ACP_INSTALL") != "opencode" {
		t.Skip("set HREADER_QA_ACP_INSTALL=opencode to install the real OpenCode binary")
	}
	installRealRegistryAgent(t, "opencode")
}

func installRealRegistryAgent(t *testing.T, registryID string) {
	t.Helper()
	store := NewStore(t.TempDir())
	catalog, err := store.LoadCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	agent, ok := catalog.Index.AgentByID(registryID)
	if !ok {
		t.Fatalf("%s is missing from the real registry", registryID)
	}
	target, ok := agent.TargetFor(PlatformKey())
	if !ok {
		t.Fatalf("%s has no target for this platform", registryID)
	}
	result, err := store.Install(context.Background(), agent, target, func(progress Progress) {
		t.Logf("%s %d%% %s", progress.Phase, progress.Percent, progress.Message)
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Executable == "" || len(result.Args) == 0 {
		t.Fatalf("unexpected real install result: %+v", result)
	}
	t.Logf("installed %s %s: %s %v", result.AgentID, result.Version, result.Executable, result.Args)
}

func TestLocalDiscoveryRealEnvironment(t *testing.T) {
	if os.Getenv("HREADER_QA_ACP_LOCAL") != "1" {
		t.Skip("set HREADER_QA_ACP_LOCAL=1 to inspect local Codex and OpenCode discovery")
	}
	for _, id := range []string{"codex-acp", "opencode"} {
		discovery := DetectLocal(id)
		t.Logf("%s found=%v ready=%v message=%s acp=%+v cli=%+v", id, discovery.Found, discovery.Ready, discovery.Message, discovery.ACP, discovery.CLI)
	}
}

func TestLaunchesDirectlyUsesCurrentPlatformRules(t *testing.T) {
	if runtime.GOOS == "windows" {
		if LaunchesDirectly("./cursor-agent.cmd") {
			t.Fatal("Windows command shims must not be launched directly")
		}
		if !LaunchesDirectly("./opencode.exe") {
			t.Fatal("Windows executables must be launchable")
		}
		return
	}
	if !LaunchesDirectly("./cursor-agent.cmd") {
		t.Fatal("non-Windows commands should be launchable")
	}
}

func makeTestZip(t *testing.T, name string, content []byte, mode os.FileMode) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	header := &zip.FileHeader{Name: name, Method: zip.Deflate}
	header.SetMode(mode)
	file, err := writer.CreateHeader(header)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func sha256Hex(data []byte) string {
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}
