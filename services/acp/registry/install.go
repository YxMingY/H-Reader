package registry

import (
	"archive/tar"
	"archive/zip"
	"compress/bzip2"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// Install progress phases reported to the settings UI.
const (
	PhaseDownload = "download"
	PhaseVerify   = "verify"
	PhaseExtract  = "extract"
	PhaseInstall  = "install"
	PhaseActivate = "activate"
)

var (
	// ErrNotInstalled reports a missing or incomplete managed installation.
	ErrNotInstalled = errors.New("外部 Agent 尚未安装或安装不完整")
	// ErrInstallCancelled is returned when the user cancels an installation.
	ErrInstallCancelled = errors.New("安装已取消")
)

const installRecordName = "install.json"

// InstallRecord is written last in a version directory. Its presence marks a
// complete, activatable installation.
type InstallRecord struct {
	SchemaVersion int               `json:"schema_version"`
	AgentID       string            `json:"agent_id"`
	Name          string            `json:"name"`
	Version       string            `json:"version"`
	Distribution  string            `json:"distribution"`
	Executable    string            `json:"executable,omitempty"`
	NodeEntry     string            `json:"node_entry,omitempty"`
	Args          []string          `json:"args,omitempty"`
	Env           map[string]string `json:"env,omitempty"`
	Unverified    bool              `json:"unverified,omitempty"`
	InstalledAt   time.Time         `json:"installed_at"`
}

// InstallResult is a launch command for a managed installation. Unverified is
// true when the registry and GitHub provided no checksum.
type InstallResult struct {
	AgentID      string
	Name         string
	Version      string
	Distribution string
	Executable   string
	Args         []string
	Env          map[string]string
	Root         string
	Unverified   bool
	InstalledAt  time.Time
}

// Progress describes one installation stage.
type Progress struct {
	Phase   string
	Percent int
	Message string
}

type progressReporter struct {
	fn      func(Progress)
	lastKey string
}

func (p *progressReporter) report(phase string, percent int, message string) {
	if p == nil || p.fn == nil {
		return
	}
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	key := fmt.Sprintf("%s:%d:%s", phase, percent, message)
	if key == p.lastKey {
		return
	}
	p.lastKey = key
	p.fn(Progress{Phase: phase, Percent: percent, Message: message})
}

// Install downloads and activates a registry entry. The previous version, if
// any, is left untouched until the new record is complete.
func (s *Store) Install(ctx context.Context, agent Agent, target Target, progress func(Progress)) (InstallResult, error) {
	if err := validateAgentIdentity(agent); err != nil {
		return InstallResult{}, err
	}
	switch target.Kind {
	case KindBinary:
		return s.installBinary(ctx, agent, target.Binary, progress)
	case KindNPX:
		return s.installNPX(ctx, agent, target.NPX, progress)
	case KindUVX:
		return InstallResult{}, errors.New("首版尚未支持 uvx 分发，请使用本机安装或手动添加 Agent")
	default:
		return InstallResult{}, errors.New("此 Agent 没有适用于当前平台的安装包")
	}
}

func (s *Store) installBinary(ctx context.Context, agent Agent, target BinaryTarget, progress func(Progress)) (InstallResult, error) {
	reporter := &progressReporter{fn: progress}
	if strings.TrimSpace(target.Archive) == "" {
		return InstallResult{}, errors.New("目录条目缺少下载地址")
	}
	if !LaunchesDirectly(target.Cmd) {
		return InstallResult{}, errors.New("此平台的启动命令是命令行脚本，首版暂不支持；请手动添加 Agent")
	}
	if existing, err := s.Resolve(agent.ID, agent.Version); err == nil {
		reporter.report(PhaseActivate, 100, "已安装")
		return existing, nil
	}
	checksum := strings.TrimSpace(target.SHA256)
	if checksum == "" {
		if digest, ok := s.resolveGitHubDigest(ctx, target.Archive); ok {
			checksum = strings.TrimSpace(digest)
		}
	}
	if err := ctx.Err(); err != nil {
		return InstallResult{}, ErrInstallCancelled
	}
	unverified := checksum == ""
	staging, err := s.newStagingDir()
	if err != nil {
		return InstallResult{}, err
	}
	defer os.RemoveAll(staging)

	reportContext(ctx, reporter, PhaseDownload, 2, "正在下载 "+agent.Name)
	archivePath := filepath.Join(staging, "archive"+archiveSuffix(target.Archive))
	if err := s.download(ctx, target.Archive, archivePath, func(percent int) {
		reporter.report(PhaseDownload, 2+percent*58/100, "正在下载 "+agent.Name)
	}); err != nil {
		return InstallResult{}, err
	}
	if unverified {
		reportContext(ctx, reporter, PhaseVerify, 62, "目录未提供 SHA-256，跳过完整性校验")
	} else {
		reportContext(ctx, reporter, PhaseVerify, 62, "正在校验文件完整性")
		if err := verifySHA256(archivePath, checksum); err != nil {
			return InstallResult{}, err
		}
	}
	reportContext(ctx, reporter, PhaseExtract, 72, "正在解包")
	filesDir := filepath.Join(staging, "files")
	if err := os.MkdirAll(filesDir, 0o755); err != nil {
		return InstallResult{}, err
	}
	if err := extractArchive(ctx, archivePath, filesDir, path.Base(unixSlash(target.Cmd))); err != nil {
		return InstallResult{}, err
	}
	_ = os.Remove(archivePath)
	reportContext(ctx, reporter, PhaseActivate, 90, "正在检查启动文件")
	executable, relative, err := resolveInstalledFile(filesDir, target.Cmd)
	if err != nil {
		return InstallResult{}, err
	}
	if err := ensureExecutable(executable); err != nil {
		return InstallResult{}, err
	}
	record := InstallRecord{
		SchemaVersion: 1, AgentID: agent.ID, Name: agent.Name, Version: agent.Version,
		Distribution: KindBinary, Executable: relative, Args: append([]string{}, target.Args...),
		Env: cloneEnv(target.Env), Unverified: unverified, InstalledAt: s.now().UTC(),
	}
	reportContext(ctx, reporter, PhaseActivate, 96, "正在启用 "+agent.Version)
	return s.activate(ctx, staging, record)
}

var packageSpecPattern = regexp.MustCompile(`^(@[a-z0-9][a-z0-9._-]*/)?[a-z0-9][a-z0-9._-]*(@[0-9A-Za-z][0-9A-Za-z.+-]*)?$`)

func (s *Store) installNPX(ctx context.Context, agent Agent, target NPXDistribution, progress func(Progress)) (InstallResult, error) {
	reporter := &progressReporter{fn: progress}
	spec := strings.TrimSpace(target.Package)
	if spec == "" {
		return InstallResult{}, errors.New("目录条目缺少 npm 包名")
	}
	if !packageSpecPattern.MatchString(spec) {
		return InstallResult{}, fmt.Errorf("npm 包名格式无效：%s", spec)
	}
	if existing, err := s.Resolve(agent.ID, agent.Version); err == nil {
		reporter.report(PhaseActivate, 100, "已安装")
		return existing, nil
	}
	node, ok := s.resolveNode()
	if !ok || node.NPM == "" {
		return InstallResult{}, errors.New("安装此 Agent 需要 Node.js 与 npm，请先安装 Node.js 后重试")
	}
	staging, err := s.newStagingDir()
	if err != nil {
		return InstallResult{}, err
	}
	defer os.RemoveAll(staging)
	filesDir := filepath.Join(staging, "files")
	if err := os.MkdirAll(filesDir, 0o700); err != nil {
		return InstallResult{}, err
	}

	reportContext(ctx, reporter, PhaseInstall, 10, "正在通过 npm 安装 "+spec)
	if err := s.runPackageInstall(ctx, filesDir, spec); err != nil {
		return InstallResult{}, err
	}
	reportContext(ctx, reporter, PhaseInstall, 82, "正在识别 npm 入口")
	packageDir, err := packageDirectory(filesDir, spec)
	if err != nil {
		return InstallResult{}, err
	}
	_, relative, err := packageEntry(filesDir, packageDir)
	if err != nil {
		return InstallResult{}, err
	}
	record := InstallRecord{
		SchemaVersion: 1, AgentID: agent.ID, Name: agent.Name, Version: agent.Version,
		Distribution: KindNPX, NodeEntry: relative, Args: append([]string{}, target.Args...),
		Env: cloneEnv(target.Env), InstalledAt: s.now().UTC(),
	}
	reportContext(ctx, reporter, PhaseActivate, 94, "正在启用 "+agent.Version)
	return s.activate(ctx, staging, record)
}

func (s *Store) resolveNode() (NodeRuntime, bool) {
	if s.node == nil {
		return FindNodeRuntime()
	}
	return s.node()
}

func (s *Store) resolveGitHubDigest(ctx context.Context, archiveURL string) (string, bool) {
	if s.githubDigest != nil {
		return s.githubDigest(ctx, archiveURL)
	}
	base := s.githubAPIBase
	if base == "" {
		base = defaultGitHubAPIBase
	}
	return githubReleaseAssetSHA256(ctx, s.client, base, archiveURL)
}

func (s *Store) runPackageInstall(ctx context.Context, filesDir, spec string) error {
	if s.installPackage != nil {
		return s.installPackage(ctx, filesDir, spec)
	}
	node, ok := s.resolveNode()
	if !ok || node.NPM == "" {
		return errors.New("安装此 Agent 需要 Node.js 与 npm，请先安装 Node.js 后重试")
	}
	arguments := []string{
		node.NPM, "install", "--prefix", filesDir,
		"--no-save", "--no-package-lock", "--no-audit", "--no-fund", "--loglevel=error", spec,
	}
	command := exec.CommandContext(ctx, node.Node, arguments...)
	command.Dir = filesDir
	command.Env = append(os.Environ(), "npm_config_update_notifier=false", "npm_config_fund=false", "npm_config_audit=false")
	command.WaitDelay = 5 * time.Second
	output, err := command.CombinedOutput()
	if err != nil {
		if ctx.Err() != nil {
			return ErrInstallCancelled
		}
		return fmt.Errorf("npm 安装失败：%w（%s）", err, tailText(string(output), 600))
	}
	return nil
}

func (s *Store) activate(ctx context.Context, staging string, record InstallRecord) (InstallResult, error) {
	if err := ctx.Err(); err != nil {
		return InstallResult{}, ErrInstallCancelled
	}
	if err := writeJSONAtomic(filepath.Join(staging, installRecordName), record); err != nil {
		return InstallResult{}, err
	}
	finalDir := s.versionDir(record.AgentID, record.Version)
	if err := os.MkdirAll(filepath.Dir(finalDir), 0o700); err != nil {
		return InstallResult{}, err
	}
	reuseExisting := false
	if _, err := os.Stat(finalDir); err == nil {
		if installationFilesValid(finalDir, record) {
			// Another runtime completed the same version while we prepared it.
			os.RemoveAll(staging)
			reuseExisting = true
		} else {
			// A stale or broken directory can be replaced safely.
			if removeErr := os.RemoveAll(finalDir); removeErr != nil {
				return InstallResult{}, removeErr
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return InstallResult{}, ErrInstallCancelled
	}
	if !reuseExisting {
		if err := os.Rename(staging, finalDir); err != nil {
			return InstallResult{}, fmt.Errorf("启用安装失败：%w", err)
		}
	}
	return s.Resolve(record.AgentID, record.Version)
}

// installationFilesValid checks the payload recorded in install.json without
// requiring Node.js. A version whose payload disappeared can be reinstalled.
func installationFilesValid(finalDir string, record InstallRecord) bool {
	data, err := os.ReadFile(filepath.Join(finalDir, installRecordName))
	if err != nil {
		return false
	}
	var existing InstallRecord
	if err := json.Unmarshal(data, &existing); err != nil {
		return false
	}
	relative := existing.Executable
	if existing.Distribution == KindNPX {
		relative = existing.NodeEntry
	}
	if relative == "" {
		return false
	}
	_, _, err = resolveInstalledFile(filepath.Join(finalDir, "files"), relative)
	return err == nil
}

func (s *Store) newStagingDir() (string, error) {
	root := filepath.Join(s.root, tempRootName)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	return os.MkdirTemp(root, "install-*")
}

func (s *Store) versionDir(agentID, version string) string {
	return filepath.Join(s.root, installRootName, agentID, version)
}

// Resolve returns the verified launch command for an installed version.
func (s *Store) Resolve(agentID, version string) (InstallResult, error) {
	if !safeSegment(agentID) || !safeSegment(version) {
		return InstallResult{}, errors.New("Agent 安装标识无效")
	}
	dir := s.versionDir(agentID, version)
	data, err := os.ReadFile(filepath.Join(dir, installRecordName))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return InstallResult{}, ErrNotInstalled
		}
		return InstallResult{}, err
	}
	var record InstallRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return InstallResult{}, fmt.Errorf("读取安装记录失败：%w", err)
	}
	if record.AgentID != agentID || record.Version != version {
		return InstallResult{}, ErrNotInstalled
	}
	filesDir := filepath.Join(dir, "files")
	result := InstallResult{
		AgentID: record.AgentID, Name: record.Name, Version: record.Version,
		Distribution: record.Distribution, Root: dir, InstalledAt: record.InstalledAt,
		Env: cloneEnv(record.Env), Args: append([]string{}, record.Args...),
		Unverified: record.Unverified,
	}
	switch record.Distribution {
	case KindBinary:
		executable, _, err := resolveInstalledFile(filesDir, record.Executable)
		if err != nil {
			return InstallResult{}, ErrNotInstalled
		}
		result.Executable = executable
		return result, nil
	case KindNPX:
		node, ok := s.resolveNode()
		if !ok {
			return InstallResult{}, errors.New("此 Agent 通过 npm 分发，需要 Node.js；请安装 Node.js 后重试")
		}
		entry, _, err := resolveInstalledFile(filesDir, record.NodeEntry)
		if err != nil {
			return InstallResult{}, ErrNotInstalled
		}
		result.Executable = node.Node
		result.Args = append([]string{entry}, record.Args...)
		return result, nil
	default:
		return InstallResult{}, ErrNotInstalled
	}
}

// FilesPresent reports whether a version's recorded payload still exists. It
// does not require Node.js or any other runtime.
func (s *Store) FilesPresent(agentID, version string) bool {
	if !safeSegment(agentID) || !safeSegment(version) {
		return false
	}
	dir := s.versionDir(agentID, version)
	data, err := os.ReadFile(filepath.Join(dir, installRecordName))
	if err != nil {
		return false
	}
	var record InstallRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return false
	}
	if record.AgentID != agentID || record.Version != version {
		return false
	}
	return installationFilesValid(dir, record)
}

// RemoveVersion deletes one managed version. The active configuration must be
// updated separately.
func (s *Store) RemoveVersion(agentID, version string) error {
	if !safeSegment(agentID) || !safeSegment(version) {
		return errors.New("Agent 安装标识无效")
	}
	return os.RemoveAll(s.versionDir(agentID, version))
}

// Remove deletes every managed version of an agent.
func (s *Store) Remove(agentID string) error {
	if !safeSegment(agentID) {
		return errors.New("Agent 安装标识无效")
	}
	return os.RemoveAll(filepath.Join(s.root, installRootName, agentID))
}

func (s *Store) download(ctx context.Context, rawURL, destination string, progress func(int)) error {
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return fmt.Errorf("下载地址无效：%s", rawURL)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	request.Header.Set("User-Agent", "H-Reader ACP installer")
	client := s.client
	if client == nil {
		client = &http.Client{Timeout: 0}
	}
	response, err := client.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return ErrInstallCancelled
		}
		return fmt.Errorf("下载 Agent 失败：%w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("下载 Agent 失败：HTTP %d", response.StatusCode)
	}
	file, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	reader := &countingReader{ctx: ctx, reader: response.Body, total: response.ContentLength, progress: progress}
	_, copyErr := io.Copy(file, io.LimitReader(reader, 1<<30))
	closeErr := file.Close()
	if copyErr != nil {
		if ctx.Err() != nil {
			return ErrInstallCancelled
		}
		return fmt.Errorf("下载 Agent 失败：%w", copyErr)
	}
	if closeErr != nil {
		return closeErr
	}
	return nil
}

type countingReader struct {
	ctx      context.Context
	reader   io.Reader
	total    int64
	done     int64
	progress func(int)
}

func (r *countingReader) Read(buffer []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.reader.Read(buffer)
	r.done += int64(n)
	if r.progress != nil && r.total > 0 {
		r.progress(int(r.done * 100 / r.total))
	}
	return n, err
}

func verifySHA256(filePath, expected string) error {
	file, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return err
	}
	actual := hex.EncodeToString(hash.Sum(nil))
	if !strings.EqualFold(actual, strings.TrimSpace(expected)) {
		return fmt.Errorf("Agent 安装包校验失败：期望 %s，实际 %s", strings.ToLower(expected), actual)
	}
	return nil
}

func archiveSuffix(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	value := rawURL
	if err == nil {
		value = parsed.Path
	}
	lower := strings.ToLower(value)
	for _, suffix := range []string{".tar.gz", ".tar.bz2", ".tbz2", ".tgz", ".zip", ".tar"} {
		if strings.HasSuffix(lower, suffix) {
			return suffix
		}
	}
	return ""
}

func extractArchive(ctx context.Context, archivePath, dest, defaultName string) error {
	lower := strings.ToLower(archivePath)
	switch {
	case strings.HasSuffix(lower, ".zip"):
		return extractZip(ctx, archivePath, dest)
	case strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz"):
		return extractTar(ctx, archivePath, dest, func(reader io.Reader) (io.Reader, error) {
			return gzip.NewReader(reader)
		})
	case strings.HasSuffix(lower, ".tar.bz2") || strings.HasSuffix(lower, ".tbz2"):
		return extractTar(ctx, archivePath, dest, func(reader io.Reader) (io.Reader, error) {
			return bzip2.NewReader(reader), nil
		})
	case strings.HasSuffix(lower, ".tar"):
		return extractTar(ctx, archivePath, dest, func(reader io.Reader) (io.Reader, error) {
			return reader, nil
		})
	default:
		file, err := os.Open(archivePath)
		if err != nil {
			return err
		}
		defer file.Close()
		name := defaultName
		if name == "" || name == "." || name == "/" {
			name = "agent"
		}
		target, err := secureJoin(dest, name)
		if err != nil {
			return err
		}
		if err := copyContext(ctx, target, file, 0o755); err != nil {
			return err
		}
		return ensureExecutable(target)
	}
}

func extractZip(ctx context.Context, archivePath, dest string) error {
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		return fmt.Errorf("解包 ZIP 失败：%w", err)
	}
	defer reader.Close()
	for _, entry := range reader.File {
		if err := ctx.Err(); err != nil {
			return ErrInstallCancelled
		}
		target, err := secureJoin(dest, entry.Name)
		if err != nil {
			return err
		}
		if entry.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		source, err := entry.Open()
		if err != nil {
			return err
		}
		mode := entry.Mode().Perm()
		if entry.Mode()&os.ModeSymlink != 0 {
			data, readErr := io.ReadAll(io.LimitReader(source, 1<<20))
			source.Close()
			if readErr != nil {
				return readErr
			}
			linkTarget, linkErr := secureLinkTarget(dest, target, string(data))
			if linkErr != nil {
				return linkErr
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if err := os.Symlink(linkTarget, target); err != nil {
				return err
			}
			continue
		}
		if mode == 0 {
			mode = 0o644
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			source.Close()
			return err
		}
		writeErr := copyContext(ctx, target, source, mode)
		source.Close()
		if writeErr != nil {
			return writeErr
		}
	}
	return nil
}

func extractTar(ctx context.Context, archivePath, dest string, wrap func(io.Reader) (io.Reader, error)) error {
	file, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer file.Close()
	stream, err := wrap(file)
	if err != nil {
		return fmt.Errorf("解包 Agent 失败：%w", err)
	}
	reader := tar.NewReader(stream)
	for {
		if err := ctx.Err(); err != nil {
			return ErrInstallCancelled
		}
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("解包 Agent 失败：%w", err)
		}
		target, err := secureJoin(dest, header.Name)
		if err != nil {
			return err
		}
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			mode := os.FileMode(header.Mode).Perm()
			if mode == 0 {
				mode = 0o644
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if err := copyContext(ctx, target, reader, mode); err != nil {
				return err
			}
		case tar.TypeSymlink:
			linkTarget, err := secureLinkTarget(dest, target, header.Linkname)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if err := os.Symlink(linkTarget, target); err != nil {
				return err
			}
		case tar.TypeLink:
			linkSource, err := secureJoin(dest, header.Linkname)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if err := os.Link(linkSource, target); err != nil {
				return err
			}
		}
	}
}

func copyContext(ctx context.Context, destination string, source io.Reader, mode os.FileMode) error {
	file, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(file, &ctxReader{ctx: ctx, reader: source})
	closeErr := file.Close()
	if copyErr != nil {
		if ctx.Err() != nil {
			return ErrInstallCancelled
		}
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	return nil
}

type ctxReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r *ctxReader) Read(buffer []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(buffer)
}

func secureJoin(root, name string) (string, error) {
	normalized := strings.TrimPrefix(unixSlash(name), "/")
	cleaned := path.Clean(normalized)
	if cleaned == "." || cleaned == "" || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("安装包包含无效路径：%s", name)
	}
	platformPath := filepath.FromSlash(cleaned)
	if filepath.VolumeName(platformPath) != "" || strings.ContainsRune(platformPath, 0) {
		return "", fmt.Errorf("安装包包含无效路径：%s", name)
	}
	target := filepath.Join(root, platformPath)
	relative, err := filepath.Rel(root, target)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) || filepath.IsAbs(relative) {
		return "", fmt.Errorf("安装包包含越界路径：%s", name)
	}
	return target, nil
}

func secureLinkTarget(root, linkPath, linkName string) (string, error) {
	var target string
	if filepath.IsAbs(unixSlash(linkName)) {
		return "", fmt.Errorf("安装包包含绝对符号链接：%s", linkName)
	}
	target = filepath.Join(filepath.Dir(linkPath), filepath.FromSlash(unixSlash(linkName)))
	relative, err := filepath.Rel(root, target)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) || filepath.IsAbs(relative) {
		return "", fmt.Errorf("安装包包含越界符号链接：%s", linkName)
	}
	return target, nil
}

func resolveInstalledFile(filesDir, relative string) (string, string, error) {
	cleaned := strings.TrimPrefix(unixSlash(relative), "./")
	if cleaned == "" {
		return "", "", errors.New("安装记录缺少启动文件")
	}
	target, err := secureJoin(filesDir, cleaned)
	if err != nil {
		return "", "", err
	}
	info, err := os.Stat(target)
	if err != nil || !info.Mode().IsRegular() {
		return "", "", ErrNotInstalled
	}
	rel, err := filepath.Rel(filesDir, target)
	if err != nil {
		return "", "", err
	}
	return target, filepath.ToSlash(rel), nil
}

func ensureExecutable(filePath string) error {
	if runtime.GOOS == "windows" {
		if filepath.Ext(filePath) != ".exe" {
			return fmt.Errorf("启动文件不是 Windows 可执行文件：%s", filepath.Base(filePath))
		}
		return nil
	}
	info, err := os.Stat(filePath)
	if err != nil {
		return err
	}
	if info.Mode()&0o111 == 0 {
		if err := os.Chmod(filePath, info.Mode().Perm()|0o755); err != nil {
			return fmt.Errorf("启动文件不可执行：%w", err)
		}
	}
	return nil
}

func validateAgentIdentity(agent Agent) error {
	if !safeSegment(agent.ID) || !safeSegment(agent.Version) {
		return errors.New("目录条目的 Agent ID 或版本无效")
	}
	if strings.TrimSpace(agent.Name) == "" {
		return errors.New("目录条目缺少 Agent 名称")
	}
	return nil
}

func safeSegment(value string) bool {
	if value == "" || value == "." || value == ".." {
		return false
	}
	if strings.ContainsAny(value, `/\`) || strings.ContainsRune(value, 0) {
		return false
	}
	if runtime.GOOS == "windows" && strings.ContainsRune(value, ':') {
		return false
	}
	return filepath.Base(value) == value
}

func cloneEnv(env map[string]string) map[string]string {
	if len(env) == 0 {
		return nil
	}
	clone := make(map[string]string, len(env))
	for key, value := range env {
		clone[key] = value
	}
	return clone
}

func reportContext(ctx context.Context, reporter *progressReporter, phase string, percent int, message string) {
	if ctx.Err() != nil {
		return
	}
	reporter.report(phase, percent, message)
}

func packageDirectory(filesDir, spec string) (string, error) {
	packageName := npmPackageName(spec)
	dir := filepath.Join(filesDir, "node_modules", filepath.FromSlash(packageName))
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("npm 安装完成，但未找到包目录 %s", packageName)
	}
	return dir, nil
}

func npmPackageName(spec string) string {
	if strings.HasPrefix(spec, "@") {
		if index := strings.Index(spec[1:], "@"); index >= 0 {
			return spec[:index+1]
		}
		return spec
	}
	if index := strings.Index(spec, "@"); index >= 0 {
		return spec[:index]
	}
	return spec
}

func packageEntry(filesDir, packageDir string) (string, string, error) {
	manifest, err := readPackageManifest(packageDir)
	if err != nil {
		return "", "", fmt.Errorf("读取 npm 包信息失败：%w", err)
	}
	entry := manifestEntryPath(packageDir, manifest)
	if entry == "" {
		return "", "", errors.New("npm 包没有提供可启动的入口文件")
	}
	info, err := os.Stat(entry)
	if err != nil || !info.Mode().IsRegular() {
		return "", "", fmt.Errorf("npm 包入口不存在：%s", entry)
	}
	relative, err := filepath.Rel(filesDir, entry)
	if err != nil {
		return "", "", err
	}
	return entry, filepath.ToSlash(relative), nil
}

func tailText(text string, limit int) string {
	text = strings.TrimSpace(text)
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return "…" + string(runes[len(runes)-limit:])
}
