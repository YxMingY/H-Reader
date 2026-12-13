package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/mod/semver"
)

const maxPackage = 512 << 20

type Status struct {
	CurrentVersion string `json:"currentVersion"`
	Version        string `json:"version"`
	ReleaseURL     string `json:"releaseURL"`
	CanInstall     bool   `json:"canInstall"`
	Error          string `json:"error"`
	InstallError   string `json:"installError"`
}

type asset struct {
	Name   string `json:"name"`
	Digest string `json:"digest"`
	Size   int64  `json:"size"`
}

type release struct {
	Tag        string  `json:"tag_name"`
	Draft      bool    `json:"draft"`
	Prerelease bool    `json:"prerelease"`
	Assets     []asset `json:"assets"`
}

type releaseSource struct {
	name       string
	api        string
	repository string
}

func (source releaseSource) assetURL(tag, name string) string {
	return source.repository + "/releases/download/" + tag + "/" + name
}

type downloadOption struct {
	source    releaseSource
	tag       string
	asset     asset
	manifests []string
}

type Service struct {
	version      string
	installError string
	client       *http.Client
	sources      []releaseSource
	target       target
	mu           sync.Mutex
	selected     []downloadOption
	selectedTag  string
	prepared     bool
}

func New(version, installError string) *Service {
	return &Service{
		version: version, installError: installError,
		sources: []releaseSource{
			{"GitHub", "https://api.github.com/repos/YxMingY/H-Reader/releases", "https://github.com/YxMingY/H-Reader"},
			{"Gitee", "https://gitee.com/api/v5/repos/xming-kaede/hreader/releases", "https://gitee.com/xming-kaede/hreader"},
		},
		target: currentTarget(),
		client: &http.Client{
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				switch req.URL.Host {
				case "api.github.com", "github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com",
					"gitee.com", "foruda.gitee.com":
					if req.URL.Scheme == "https" && len(via) < 5 {
						return nil
					}
				}
				return fmt.Errorf("不受支持的更新下载地址")
			},
		},
	}
}

func (s *Service) Check(ctx context.Context) Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := Status{CurrentVersion: s.version, InstallError: s.installError}
	s.installError = ""
	s.selected, s.selectedTag = nil, ""

	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	currentVersion := versionTag(s.version)
	if !semver.IsValid(currentVersion) {
		result.Error = "无法识别当前版本"
		return result
	}
	type sourceResult struct {
		release release
		err     error
	}
	results := make([]sourceResult, len(s.sources))
	var checks sync.WaitGroup
	for i, source := range s.sources {
		checks.Go(func() {
			results[i].release, results[i].err = s.latest(ctx, source.api, currentVersion)
		})
	}
	checks.Wait()
	available := false
	for i, checked := range results {
		if checked.err != nil {
			continue
		}
		available = true
		tag := checked.release.Tag
		if semver.Compare(versionTag(tag), versionTag(s.selectedTag)) > 0 {
			s.selectedTag = tag
			result.Version = tag
			result.ReleaseURL = s.sources[i].repository + "/releases/tag/" + tag
		}
	}
	if !available {
		result.Error = "检查更新失败，请稍后重试"
		return result
	}
	for i, checked := range results {
		if s.selectedTag == "" || versionTag(checked.release.Tag) != versionTag(s.selectedTag) {
			continue
		}
		if option := s.downloadOption(s.sources[i], checked.release); option.asset.Name != "" {
			if len(s.selected) == 0 {
				result.ReleaseURL = option.source.repository + "/releases/tag/" + option.tag
			}
			s.selected = append(s.selected, option)
		}
	}
	result.CanInstall = len(s.selected) > 0
	return result
}

func (s *Service) latest(ctx context.Context, api, currentVersion string) (release, error) {
	const pageSize = 30
	var latest release
	best := currentVersion
	for page := 1; ; page++ {
		resp, err := s.get(ctx, fmt.Sprintf("%s?per_page=%d&page=%d", api, pageSize, page))
		if err != nil {
			return release{}, err
		}
		var releases []release
		err = json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&releases)
		resp.Body.Close()
		if err != nil {
			return release{}, err
		}
		for _, candidate := range releases {
			tag := versionTag(candidate.Tag)
			if candidate.Draft || !semver.IsValid(tag) ||
				((candidate.Prerelease || semver.Prerelease(tag) != "") && semver.Prerelease(currentVersion) == "") {
				continue
			}
			if semver.Compare(tag, best) > 0 {
				latest, best = candidate, tag
			}
		}
		if len(releases) < pageSize {
			return latest, nil
		}
	}
}

func versionTag(version string) string {
	if version == "" {
		return ""
	}
	tag := "v" + strings.TrimPrefix(version, "v")
	// Release tags carry major, minor and patch even though semver allows shortcuts.
	core := strings.SplitN(strings.SplitN(tag, "-", 2)[0], "+", 2)[0]
	if strings.Count(core, ".") != 2 {
		return ""
	}
	return tag
}

func (s *Service) Install(ctx context.Context, version string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.prepared || version != s.selectedTag || len(s.selected) == 0 {
		return fmt.Errorf("请重新检查可用更新")
	}
	dir, err := os.MkdirTemp("", stagePrefix)
	if err != nil {
		return fmt.Errorf("无法创建更新目录：%w", err)
	}
	defer func() {
		if !s.prepared {
			_ = os.RemoveAll(dir)
		}
	}()
	path, digest, err := s.downloadUpdate(ctx, dir)
	if err != nil {
		return fmt.Errorf("下载更新失败：%w", err)
	}
	if err := startInstaller(dir, path, digest, s.target); err != nil {
		return fmt.Errorf("无法启动更新：%w", err)
	}
	s.prepared = true
	return nil
}

func (s *Service) downloadUpdate(ctx context.Context, dir string) (string, string, error) {
	var failures []error
	for _, option := range s.selected {
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		attempt, cancel := context.WithTimeout(ctx, 10*time.Minute)
		path := filepath.Join(dir, option.asset.Name)
		digest, err := s.resolveDigest(attempt, option)
		if err == nil {
			err = s.download(attempt, path, option, digest)
		}
		cancel()
		if err == nil {
			return path, digest, nil
		}
		_ = os.Remove(path)
		failures = append(failures, fmt.Errorf("%s：%w", option.source.name, err))
	}
	return "", "", errors.Join(failures...)
}

func (s *Service) download(ctx context.Context, path string, option downloadOption, expectedDigest string) error {
	resp, err := s.get(ctx, option.source.assetURL(option.tag, option.asset.Name))
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	digest := sha256.New()
	limit := int64(maxPackage)
	if option.asset.Size > 0 {
		limit = option.asset.Size
	}
	size, err := io.Copy(io.MultiWriter(file, digest), io.LimitReader(resp.Body, limit+1))
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if size < 1 || size > limit || (option.asset.Size > 0 && size != option.asset.Size) ||
		"sha256:"+hex.EncodeToString(digest.Sum(nil)) != expectedDigest {
		return fmt.Errorf("安装包校验失败")
	}
	return nil
}

func (s *Service) get(ctx context.Context, address string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "H-Reader/"+s.version)
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("服务器返回 HTTP %d", resp.StatusCode)
	}
	return resp, nil
}
