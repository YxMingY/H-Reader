package registry

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Local candidate kinds. ACP candidates can be launched as an ACP server;
// CLI candidates exist on disk but need an adapter first.
const (
	LocalKindACP = "acp"
	LocalKindCLI = "cli"
)

// LocalCandidate is one locally discovered launch entry.
type LocalCandidate struct {
	Kind       string   `json:"kind"`
	Source     string   `json:"source"`
	Name       string   `json:"name"`
	Executable string   `json:"executable"`
	Args       []string `json:"args"`
}

// LocalDiscovery separates launchable ACP entries from plain CLIs.
type LocalDiscovery struct {
	RegistryID string `json:"registryId"`
	// Found reports whether any ACP or CLI candidate exists on this machine.
	Found bool `json:"found"`
	// Ready reports whether an ACP-capable candidate exists.
	Ready    bool             `json:"ready"`
	Message  string           `json:"message"`
	NextStep string           `json:"nextStep,omitempty"`
	ACP      []LocalCandidate `json:"acp"`
	CLI      []LocalCandidate `json:"cli"`
}

type localCollector struct {
	discovery *LocalDiscovery
	seen      map[string]bool
}

func newLocalCollector(discovery *LocalDiscovery) *localCollector {
	return &localCollector{discovery: discovery, seen: make(map[string]bool)}
}

func (c *localCollector) add(candidate LocalCandidate) {
	key := strings.ToLower(candidate.Executable) + "\x00" + strings.Join(candidate.Args, "\x00")
	if candidate.Executable == "" || c.seen[key] {
		return
	}
	c.seen[key] = true
	if candidate.Kind == LocalKindACP {
		c.discovery.ACP = append(c.discovery.ACP, candidate)
	} else {
		c.discovery.CLI = append(c.discovery.CLI, candidate)
	}
}

// NodeRuntime is a Node.js executable and the npm CLI script run with it.
type NodeRuntime struct {
	Node string `json:"node"`
	NPM  string `json:"npm"`
}

// FindNodeRuntime locates Node.js and npm-cli.js. npm is invoked as
// node <npm-cli.js> so Windows command shims are never executed.
func FindNodeRuntime() (NodeRuntime, bool) {
	node := findNodeExecutable()
	if node == "" {
		return NodeRuntime{}, false
	}
	return NodeRuntime{Node: node, NPM: findNPMCLI(node)}, true
}

func findNodeExecutable() string {
	for _, name := range []string{"node", "node.exe"} {
		if found, err := exec.LookPath(name); err == nil && isExecutable(found) {
			return found
		}
	}
	candidates := []string{
		filepath.Join(os.Getenv("ProgramFiles"), "nodejs", "node.exe"),
		filepath.Join(os.Getenv("ProgramFiles(x86)"), "nodejs", "node.exe"),
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "nodejs", "node.exe"),
		os.Getenv("NVM_SYMLINK"),
	}
	if node := os.Getenv("NVM_SYMLINK"); node != "" && !strings.HasSuffix(strings.ToLower(node), ".exe") {
		candidates = append(candidates, filepath.Join(node, "node.exe"))
	}
	if runtime.GOOS != "windows" {
		candidates = append(candidates, "/usr/local/bin/node", "/opt/homebrew/bin/node", "/usr/bin/node", "/bin/node")
	}
	for _, candidate := range candidates {
		if candidate != "" && isExecutable(candidate) {
			return candidate
		}
	}
	return ""
}

func findNPMCLI(node string) string {
	dir := filepath.Dir(node)
	candidates := []string{
		filepath.Join(dir, "node_modules", "npm", "bin", "npm-cli.js"),
		filepath.Join(dir, "..", "lib", "node_modules", "npm", "bin", "npm-cli.js"),
		filepath.Join(dir, "..", "..", "lib", "node_modules", "npm", "bin", "npm-cli.js"),
	}
	for _, prefix := range npmPrefixes() {
		candidates = append(candidates,
			filepath.Join(prefix, "node_modules", "npm", "bin", "npm-cli.js"),
			filepath.Join(prefix, "lib", "node_modules", "npm", "bin", "npm-cli.js"),
		)
	}
	if runtime.GOOS != "windows" {
		candidates = append(candidates,
			"/usr/local/lib/node_modules/npm/bin/npm-cli.js",
			"/usr/lib/node_modules/npm/bin/npm-cli.js",
			"/opt/homebrew/lib/node_modules/npm/bin/npm-cli.js",
		)
	}
	for _, candidate := range candidates {
		if isRegularFile(candidate) {
			return candidate
		}
	}
	return ""
}

// DetectLocal discovers the first-release agents. Other registry entries can
// still be installed or added manually.
func DetectLocal(registryID string) LocalDiscovery {
	if detector, ok := localDetectors[registryID]; ok {
		return detector()
	}
	return LocalDiscovery{
		RegistryID: registryID,
		Message:    "此 Agent 暂未提供自动检测，可从目录安装或手动添加启动命令。",
	}
}

// SupportsLocal reports whether H-Reader has a local discovery rule for an ID.
func SupportsLocal(registryID string) bool {
	_, ok := localDetectors[registryID]
	return ok
}

var localDetectors = map[string]func() LocalDiscovery{
	"codex-acp": detectCodex,
	"opencode":  detectOpenCode,
}

func detectCodex() LocalDiscovery {
	discovery := LocalDiscovery{RegistryID: "codex-acp"}
	collector := newLocalCollector(&discovery)
	add := collector.add

	for _, name := range []string{"codex-acp", "codex-acp.exe"} {
		if path, err := exec.LookPath(name); err == nil && isDirectLaunch(path) {
			add(LocalCandidate{Kind: LocalKindACP, Source: "PATH", Name: "Codex ACP", Executable: path, Args: []string{}})
		}
	}
	node, nodeOK := FindNodeRuntime()
	for _, prefix := range npmPrefixes() {
		if entry := npmPackageEntry(prefix, "@agentclientprotocol/codex-acp", "dist/index.js"); entry != "" && nodeOK {
			add(LocalCandidate{
				Kind: LocalKindACP, Source: "npm", Name: "Codex ACP",
				Executable: node.Node, Args: []string{entry},
			})
		}
	}

	for _, name := range []string{"codex", "codex.exe"} {
		if path, err := exec.LookPath(name); err == nil && isRegularFile(path) {
			add(LocalCandidate{Kind: LocalKindCLI, Source: "PATH", Name: "Codex CLI", Executable: path, Args: []string{}})
		}
	}
	for _, prefix := range npmPrefixes() {
		if entry := npmPackageEntry(prefix, "@openai/codex", "bin/codex.js"); entry != "" {
			add(LocalCandidate{Kind: LocalKindCLI, Source: "npm", Name: "Codex CLI", Executable: node.Node, Args: []string{entry}})
		}
	}

	discovery.Found = len(discovery.ACP) > 0 || len(discovery.CLI) > 0
	discovery.Ready = len(discovery.ACP) > 0
	switch {
	case discovery.Ready:
		discovery.Message = "已找到可启动的 Codex ACP 入口，可连接本机安装。"
	case len(discovery.CLI) > 0:
		discovery.Message = "已发现 Codex CLI，但还需要 ACP 适配器 codex-acp。"
		discovery.NextStep = "安装适配器"
	default:
		discovery.Message = "未找到 Codex CLI 或 codex-acp。可安装目录中的 Codex，或手动填写启动命令。"
	}
	return discovery
}

func detectOpenCode() LocalDiscovery {
	discovery := LocalDiscovery{RegistryID: "opencode"}
	collector := newLocalCollector(&discovery)
	add := collector.add

	if path, err := exec.LookPath("opencode"); err == nil && isRegularFile(path) {
		if isDirectLaunch(path) {
			add(LocalCandidate{Kind: LocalKindACP, Source: "PATH", Name: "OpenCode", Executable: path, Args: []string{"acp"}})
		} else {
			// npm creates .cmd shims; the native binary inside the package is
			// used instead so no shell is involved.
			add(LocalCandidate{Kind: LocalKindCLI, Source: "PATH", Name: "OpenCode", Executable: path, Args: []string{}})
		}
	}
	for _, prefix := range npmPrefixes() {
		for _, relative := range []string{"bin/opencode.exe", "bin/opencode"} {
			candidate := filepath.Join(prefix, "node_modules", "@opencode", "cli", filepath.FromSlash(relative))
			if isExecutable(candidate) {
				add(LocalCandidate{Kind: LocalKindACP, Source: "npm", Name: "OpenCode", Executable: candidate, Args: []string{"acp"}})
			}
		}
		if entry := npmPackageEntry(prefix, "@opencode/cli", "bin/opencode"); entry != "" && isDirectLaunch(entry) {
			add(LocalCandidate{Kind: LocalKindACP, Source: "npm", Name: "OpenCode", Executable: entry, Args: []string{"acp"}})
		}
	}
	home, _ := os.UserHomeDir()
	if home != "" {
		for _, candidate := range []string{
			filepath.Join(home, ".opencode", "bin", "opencode.exe"),
			filepath.Join(home, ".opencode", "bin", "opencode"),
			filepath.Join(home, ".local", "bin", "opencode"),
		} {
			if isExecutable(candidate) {
				add(LocalCandidate{Kind: LocalKindACP, Source: "local", Name: "OpenCode", Executable: candidate, Args: []string{"acp"}})
			}
		}
	}
	if runtime.GOOS != "windows" {
		for _, candidate := range []string{"/usr/local/bin/opencode", "/opt/homebrew/bin/opencode"} {
			if isExecutable(candidate) {
				add(LocalCandidate{Kind: LocalKindACP, Source: "PATH", Name: "OpenCode", Executable: candidate, Args: []string{"acp"}})
			}
		}
	}

	discovery.Found = len(discovery.ACP) > 0 || len(discovery.CLI) > 0
	discovery.Ready = len(discovery.ACP) > 0
	switch {
	case discovery.Ready:
		discovery.Message = "已找到本机 OpenCode，可通过 opencode acp 连接。"
	case discovery.Found:
		discovery.Message = "已发现 OpenCode 命令行入口，但未找到可直接启动的原生程序。"
		discovery.NextStep = "安装原生版本"
	default:
		discovery.Message = "未找到本机 OpenCode。可从目录安装 Windows 版本，或手动填写启动命令。"
	}
	return discovery
}

// npmPrefixes lists global npm roots and user-local installation folders.
func npmPrefixes() []string {
	home, _ := os.UserHomeDir()
	cwd, _ := os.Getwd()
	var prefixes []string
	add := func(prefix string) {
		if strings.TrimSpace(prefix) == "" {
			return
		}
		for _, existing := range prefixes {
			if strings.EqualFold(existing, prefix) {
				return
			}
		}
		prefixes = append(prefixes, prefix)
	}
	add(os.Getenv("npm_config_prefix"))
	add(os.Getenv("NPM_CONFIG_PREFIX"))
	if base := os.Getenv("APPDATA"); base != "" {
		add(filepath.Join(base, "npm"))
	}
	if base := os.Getenv("LOCALAPPDATA"); base != "" {
		add(filepath.Join(base, "npm"))
	}
	if base := os.Getenv("ProgramFiles"); base != "" {
		add(filepath.Join(base, "nodejs"))
	}
	if home != "" {
		add(filepath.Join(home, ".npm-global"))
		add(filepath.Join(home, ".local"))
	}
	if runtime.GOOS != "windows" {
		add("/usr/local")
		add("/usr")
	}
	if cwd != "" {
		add(cwd)
	}
	return prefixes
}

// npmPackageEntry resolves a package's launch entry from its package.json.
// Executable script wrappers are not used; JavaScript entries are returned so
// callers can launch them with Node directly.
func npmPackageEntry(prefix, packageName, fallback string) string {
	for _, base := range []string{
		filepath.Join(prefix, "node_modules", filepath.FromSlash(packageName)),
		filepath.Join(prefix, "lib", "node_modules", filepath.FromSlash(packageName)),
	} {
		info, err := os.Stat(base)
		if err != nil || !info.IsDir() {
			continue
		}
		if entry := packageEntryFromManifest(base); entry != "" {
			if isRegularFile(entry) {
				return entry
			}
		}
		candidate := filepath.Join(base, filepath.FromSlash(fallback))
		if isRegularFile(candidate) {
			return candidate
		}
	}
	return ""
}

func packageEntryFromManifest(packageDir string) string {
	manifest, err := readPackageManifest(packageDir)
	if err != nil {
		return ""
	}
	return manifestEntryPath(packageDir, manifest)
}

func isDirectLaunch(path string) bool {
	if runtime.GOOS != "windows" {
		return isExecutable(path)
	}
	return strings.EqualFold(filepath.Ext(path), ".exe") && isRegularFile(path)
}

func isExecutable(path string) bool {
	if !isRegularFile(path) {
		return false
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Ext(path), ".exe")
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode()&0o111 != 0
}

func isRegularFile(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}
