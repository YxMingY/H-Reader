// Package registry reads the official ACP agent registry, caches its stable
// index, and installs app-managed agent copies for the current platform.
//
// The package deliberately owns all distribution details (archives, npm
// packages, platform keys) so chat services only deal with registered agents
// and verified launch commands.
package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

const (
	// IndexURL is the stable registry index documented by the ACP project.
	IndexURL = "https://cdn.agentclientprotocol.com/registry/v1/latest/registry.json"

	indexFileName   = "registry.json"
	cacheMaxAge     = 6 * time.Hour
	fetchTimeout    = 20 * time.Second
	installRootName = "agents"
	tempRootName    = "tmp"

	// defaultGitHubAPIBase is used for release digest lookups.
	defaultGitHubAPIBase = "https://api.github.com"
)

// Distribution kinds published by the registry.
const (
	KindBinary = "binary"
	KindNPX    = "npx"
	KindUVX    = "uvx"
)

// Index is the stable registry document.
type Index struct {
	Version string  `json:"version"`
	Agents  []Agent `json:"agents"`
}

// Agent is one catalog entry.
type Agent struct {
	ID           string       `json:"id"`
	Name         string       `json:"name"`
	Version      string       `json:"version"`
	Description  string       `json:"description,omitempty"`
	Repository   string       `json:"repository,omitempty"`
	Website      string       `json:"website,omitempty"`
	Authors      []string     `json:"authors,omitempty"`
	License      string       `json:"license,omitempty"`
	LicenseURL   string       `json:"license_url,omitempty"`
	Icon         string       `json:"icon,omitempty"`
	Distribution Distribution `json:"distribution"`
}

// Distribution holds the launch methods an agent publishes.
type Distribution struct {
	Binary map[string]BinaryTarget `json:"binary,omitempty"`
	NPX    *NPXDistribution        `json:"npx,omitempty"`
	UVX    *UVXDistribution        `json:"uvx,omitempty"`
}

// BinaryTarget describes one platform archive.
type BinaryTarget struct {
	Archive string            `json:"archive"`
	SHA256  string            `json:"sha256,omitempty"`
	Cmd     string            `json:"cmd"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

// NPXDistribution describes an npm package.
type NPXDistribution struct {
	Package string            `json:"package"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

// UVXDistribution describes a PyPI package. It is parsed so the catalog can
// explain why an entry is unavailable in this release.
type UVXDistribution struct {
	Package string            `json:"package"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

// Target is the distribution chosen for one platform.
type Target struct {
	Kind   string
	Binary BinaryTarget
	NPX    NPXDistribution
	UVX    UVXDistribution
}

// TargetCapabilities describes how a target starts and what verification it
// needs. It centralizes distribution-kind branching.
type TargetCapabilities struct {
	Supported bool
	Direct    bool
	Checksum  bool
	NeedsNode bool
}

// Capabilities returns the behavior for this target's distribution kind.
func (t Target) Capabilities() TargetCapabilities {
	switch t.Kind {
	case KindBinary:
		return TargetCapabilities{
			Supported: true, Direct: LaunchesDirectly(t.Binary.Cmd),
			Checksum: strings.TrimSpace(t.Binary.SHA256) != "",
		}
	case KindNPX:
		return TargetCapabilities{Supported: true, Direct: true, Checksum: true, NeedsNode: true}
	case KindUVX:
		return TargetCapabilities{Supported: true, Direct: true}
	default:
		return TargetCapabilities{}
	}
}

// ChecksumAvailable reports whether the registry published an archive
// checksum. npm installations rely on npm's own package integrity instead.
func (t Target) ChecksumAvailable() bool {
	return t.Capabilities().Checksum
}

// DirectlyLaunchable reports whether the target starts without a shell.
func (t Target) DirectlyLaunchable() bool {
	return t.Capabilities().Direct
}

// Catalog is a loaded index and its cache state.
type Catalog struct {
	Index     Index
	FetchedAt time.Time
	Cached    bool
	Warning   string
}

type cachedIndex struct {
	FetchedAt time.Time `json:"fetched_at"`
	Index     Index     `json:"index"`
}

// Store owns the cached index and app-managed installations.
type Store struct {
	root           string
	indexURL       string
	client         *http.Client
	now            func() time.Time
	node           func() (NodeRuntime, bool)
	installPackage func(context.Context, string, string) error
	githubDigest   GitHubDigestResolver
	githubAPIBase  string
}

// GitHubDigestResolver tries to find a checksum for a GitHub release asset.
type GitHubDigestResolver func(context.Context, string) (string, bool)

// Option customizes a Store. Tests use these to avoid network and the real
// user configuration directory.
type Option func(*Store)

// WithIndexURL overrides the index endpoint.
func WithIndexURL(url string) Option {
	return func(s *Store) { s.indexURL = url }
}

// WithHTTPClient supplies the HTTP client used for index and archive reads.
func WithHTTPClient(client *http.Client) Option {
	return func(s *Store) { s.client = client }
}

// WithNow overrides the clock for cache tests.
func WithNow(now func() time.Time) Option {
	return func(s *Store) { s.now = now }
}

// WithNodeResolver overrides Node/npm discovery for npm install tests.
func WithNodeResolver(resolve func() (NodeRuntime, bool)) Option {
	return func(s *Store) { s.node = resolve }
}

// WithPackageInstaller overrides the npm invocation for installation tests.
func WithPackageInstaller(install func(context.Context, string, string) error) Option {
	return func(s *Store) { s.installPackage = install }
}

// WithGitHubDigestResolver overrides GitHub release digest lookup in tests.
func WithGitHubDigestResolver(resolve GitHubDigestResolver) Option {
	return func(s *Store) { s.githubDigest = resolve }
}

// WithGitHubAPIBase points digest lookups at a local server in tests.
func WithGitHubAPIBase(base string) Option {
	return func(s *Store) { s.githubAPIBase = base }
}

// NewStore creates a store rooted at dir. The directory holds the cached
// index and app-managed agent versions.
func NewStore(dir string, options ...Option) *Store {
	store := &Store{
		root:          dir,
		indexURL:      IndexURL,
		client:        &http.Client{},
		now:           time.Now,
		node:          FindNodeRuntime,
		githubAPIBase: defaultGitHubAPIBase,
	}
	for _, option := range options {
		option(store)
	}
	return store
}

type dirLookup struct {
	path string
	err  error
}

// DefaultRoot returns the application data directory for managed agents.
func DefaultRoot() (string, error) {
	base, err := os.UserConfigDir()
	cache, cacheErr := os.UserCacheDir()
	return defaultRootFrom(dirLookup{path: base, err: err}, dirLookup{path: cache, err: cacheErr})
}

func defaultRootFrom(configDir, cacheDir dirLookup) (string, error) {
	if configDir.err != nil || strings.TrimSpace(configDir.path) == "" {
		err := configDir.err
		if err == nil {
			err = errors.New("用户配置目录为空")
		}
		if cacheDir.err == nil && strings.TrimSpace(cacheDir.path) != "" {
			return filepath.Join(cacheDir.path, "hreader", "acp"), nil
		}
		if cacheDir.err != nil {
			err = cacheDir.err
		}
		return "", fmt.Errorf("定位 ACP 安装目录失败：%w", err)
	}
	return filepath.Join(configDir.path, "hreader", "acp"), nil
}

// DefaultStore creates the store rooted in the user's application data.
func DefaultStore(options ...Option) (*Store, error) {
	root, err := DefaultRoot()
	if err != nil {
		return nil, err
	}
	return NewStore(root, options...), nil
}

// Root reports the managed installation root.
func (s *Store) Root() string { return s.root }

// LoadCatalog returns the cached index when it is fresh, otherwise it fetches
// the stable index. A failed refresh keeps the last valid cached index.
func (s *Store) LoadCatalog(ctx context.Context) (Catalog, error) {
	cached, fetchedAt, cachedOK := s.readCache()
	if cachedOK && s.now().Sub(fetchedAt) < cacheMaxAge {
		return Catalog{Index: cached, FetchedAt: fetchedAt, Cached: true}, nil
	}
	return s.fetchAndCache(ctx, cached, fetchedAt, cachedOK, "目录已读取", "无法更新 Agent 目录")
}

// RefreshCatalog always requests the stable index. On failure it keeps the
// cached result and reports the failure through Warning.
func (s *Store) RefreshCatalog(ctx context.Context) (Catalog, error) {
	cached, fetchedAt, cachedOK := s.readCache()
	return s.fetchAndCache(ctx, cached, fetchedAt, cachedOK, "目录已刷新", "刷新 Agent 目录失败")
}

func (s *Store) fetchAndCache(ctx context.Context, cached Index, fetchedAt time.Time, cachedOK bool, writeLabel, fetchLabel string) (Catalog, error) {
	index, err := s.fetchIndex(ctx)
	if err == nil {
		if writeErr := s.writeCache(index); writeErr != nil {
			return Catalog{Index: index, FetchedAt: s.now(), Warning: writeLabel + "，但本地缓存写入失败：" + writeErr.Error()}, nil
		}
		return Catalog{Index: index, FetchedAt: s.now()}, nil
	}
	if cachedOK {
		return Catalog{
			Index: cached, FetchedAt: fetchedAt, Cached: true,
			Warning: fmt.Sprintf("%s，继续使用 %s 的缓存：%v", fetchLabel, fetchedAt.Local().Format("2006-01-02 15:04"), err),
		}, nil
	}
	return Catalog{}, fmt.Errorf("读取 ACP Agent 目录失败：%w", err)
}

// CachedCatalog reads only the local cache. It never touches the network.
func (s *Store) CachedCatalog() (Catalog, bool) {
	index, fetchedAt, ok := s.readCache()
	if !ok {
		return Catalog{}, false
	}
	return Catalog{Index: index, FetchedAt: fetchedAt, Cached: true}, true
}

func (s *Store) fetchIndex(ctx context.Context) (Index, error) {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	if s.client == nil {
		s.client = &http.Client{Timeout: fetchTimeout}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, s.indexURL, nil)
	if err != nil {
		return Index{}, err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", "H-Reader ACP registry")
	response, err := s.client.Do(request)
	if err != nil {
		return Index{}, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return Index{}, fmt.Errorf("目录服务返回 HTTP %d", response.StatusCode)
	}
	var index Index
	decoder := json.NewDecoder(response.Body)
	if err := decoder.Decode(&index); err != nil {
		return Index{}, fmt.Errorf("解析目录失败：%w", err)
	}
	if len(index.Agents) == 0 {
		return Index{}, errors.New("目录中没有 Agent")
	}
	return index, nil
}

func (s *Store) cachePath() string { return filepath.Join(s.root, indexFileName) }

func (s *Store) readCache() (Index, time.Time, bool) {
	data, err := os.ReadFile(s.cachePath())
	if err != nil {
		return Index{}, time.Time{}, false
	}
	var cached cachedIndex
	if err := json.Unmarshal(data, &cached); err != nil || len(cached.Index.Agents) == 0 {
		return Index{}, time.Time{}, false
	}
	fetchedAt := cached.FetchedAt
	if fetchedAt.IsZero() {
		if info, statErr := os.Stat(s.cachePath()); statErr == nil {
			fetchedAt = info.ModTime()
		}
	}
	return cached.Index, fetchedAt, true
}

func (s *Store) writeCache(index Index) error {
	if err := os.MkdirAll(s.root, 0o700); err != nil {
		return err
	}
	return writeJSONAtomic(s.cachePath(), cachedIndex{FetchedAt: s.now(), Index: index})
}

// AgentByID finds an entry in a loaded index.
func (i Index) AgentByID(id string) (Agent, bool) {
	for _, agent := range i.Agents {
		if agent.ID == id {
			return agent, true
		}
	}
	return Agent{}, false
}

// SortedAgents returns entries sorted by name for stable UI rendering.
func (i Index) SortedAgents() []Agent {
	agents := append([]Agent(nil), i.Agents...)
	sort.SliceStable(agents, func(a, b int) bool {
		if agents[a].Name == agents[b].Name {
			return agents[a].ID < agents[b].ID
		}
		return strings.ToLower(agents[a].Name) < strings.ToLower(agents[b].Name)
	})
	return agents
}

// PlatformKey maps the running system to the registry's platform identifier.
func PlatformKey() string {
	return PlatformKeyFor(runtime.GOOS, runtime.GOARCH, runtime.GOOS == "linux" && linuxMusl())
}

// PlatformKeyFor maps an OS and Go architecture to a registry platform key.
func PlatformKeyFor(goos, goarch string, musl bool) string {
	arch := goarch
	switch goarch {
	case "amd64":
		arch = "x86_64"
	case "arm64":
		arch = "aarch64"
	}
	key := goos + "-" + arch
	if goos == "linux" && musl {
		key += "-musl"
	}
	return key
}

// linuxMusl detects musl-based Linux distributions for binary selection.
func linuxMusl() bool {
	if _, err := os.Stat("/etc/alpine-release"); err == nil {
		return true
	}
	matches, _ := filepath.Glob("/lib/ld-musl-*.so.1")
	return len(matches) > 0
}

// TargetFor selects the distribution for a platform. Binary archives are
// preferred, then npm packages, then uvx packages.
func (a Agent) TargetFor(platform string) (Target, bool) {
	if target, ok := a.Distribution.Binary[platform]; ok && strings.TrimSpace(target.Archive) != "" {
		return Target{Kind: KindBinary, Binary: target}, true
	}
	// Linux clients should not silently use a glibc archive on musl.
	if strings.HasSuffix(platform, "-musl") {
		if _, ok := a.Distribution.Binary[strings.TrimSuffix(platform, "-musl")]; ok {
			// A non-musl build exists but is not safe to launch here.
			if a.Distribution.NPX != nil {
				return Target{Kind: KindNPX, NPX: *a.Distribution.NPX}, true
			}
			if a.Distribution.UVX != nil {
				return Target{Kind: KindUVX, UVX: *a.Distribution.UVX}, true
			}
			return Target{}, false
		}
	}
	if a.Distribution.NPX != nil && strings.TrimSpace(a.Distribution.NPX.Package) != "" {
		return Target{Kind: KindNPX, NPX: *a.Distribution.NPX}, true
	}
	if a.Distribution.UVX != nil && strings.TrimSpace(a.Distribution.UVX.Package) != "" {
		return Target{Kind: KindUVX, UVX: *a.Distribution.UVX}, true
	}
	return Target{}, false
}

// HasBinaryFor reports whether the entry has an archive for the platform.
func (a Agent) HasBinaryFor(platform string) bool {
	target, ok := a.Distribution.Binary[platform]
	return ok && strings.TrimSpace(target.Archive) != ""
}

// LaunchesDirectly reports whether the platform command is a directly
// executable file (not a Windows command shim).
func LaunchesDirectly(cmd string) bool {
	if runtime.GOOS != "windows" {
		return true
	}
	switch strings.ToLower(filepath.Ext(unixSlash(cmd))) {
	case ".exe":
		return true
	default:
		return false
	}
}

func unixSlash(value string) string {
	return strings.ReplaceAll(value, "\\", "/")
}

func writeJSONAtomic(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".acp-registry-*.json")
	if err != nil {
		return err
	}
	tempName := file.Name()
	defer os.Remove(tempName)
	if _, err := file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(tempName, path)
}
