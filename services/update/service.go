package update

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"runtime"
	"slices"
	"strings"
	"time"

	"golang.org/x/mod/semver"
)

type source struct{ name, list, home string }

var sources = []source{
	{"github", "https://api.github.com/repos/YxMingY/H-Reader/releases?per_page=100", "https://github.com/YxMingY/H-Reader"},
	{"gitee", "https://gitee.com/api/v5/repos/xming-kaede/hreader/releases?per_page=100", "https://gitee.com/xming-kaede/hreader"},
}

type Service struct {
	transfer   transfer
	beforeQuit func() error
	quit       func()
}

func NewService(beforeQuit func() error, quit func()) *Service {
	return &Service{beforeQuit: beforeQuit, quit: quit}
}

type Info struct {
	Sparkle     bool   `json:"sparkle"`
	InstallHint string `json:"installHint"`
	CanInstall  bool   `json:"canInstall"`
	Version     string `json:"version"`
	Build       int    `json:"build"`
	Channel     string `json:"channel"`
	Disabled    string `json:"disabled"`
}
type Result struct {
	ticket   ticket
	Version  string `json:"version"`
	Build    int    `json:"build"`
	Notes    string `json:"notes"`
	Size     int64  `json:"size"`
	Page     string `json:"page"`
	Download string `json:"download"`
	Source   string `json:"source"`
}

func (*Service) Info() Info {
	r, _ := Current()
	i := Info{Version: r.Version, Build: r.Build, Channel: r.Channel}
	switch {
	case PublicKey == "":
		i.Disabled = "此构建未配置更新公钥，可从项目主页查看发行版本。"
	case runtime.GOARCH != "amd64" && runtime.GOOS == "windows" || runtime.GOARCH != "arm64" && runtime.GOOS == "darwin" || runtime.GOOS != "windows" && runtime.GOOS != "darwin":
		i.Disabled = "此平台暂不支持检查更新。"
	}
	if i.Disabled == "" {
		i.CanInstall = installed()
		i.Sparkle, i.InstallHint = macCapability()
	}
	return i
}

var unavailable = errors.New("无法获取更新，请检查网络或切换更新来源。")
var invalid = errors.New("更新信息验证失败，已停止检查。")
var missing = errors.New("尚未找到此通道的签名更新清单。")
var client = &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
	if req.URL.Scheme != "https" || len(via) >= 5 {
		return unavailable
	}
	return nil
}}

func fetch(ctx context.Context, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, unavailable
	}
	req.Header.Set("User-Agent", "H-Reader-Update")
	res, err := client.Do(req)
	if err != nil {
		return nil, unavailable
	}
	defer res.Body.Close()
	if res.StatusCode == 404 {
		return nil, missing
	}
	if res.StatusCode != 200 {
		return nil, unavailable
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, unavailable
	}
	return data, nil
}

func (s *Service) Check(origin, channel string) (Result, error) {
	if reason := s.Info().Disabled; reason != "" {
		return Result{}, errors.New(reason)
	}
	r, err := Current()
	if err != nil {
		return Result{}, invalid
	}
	platform := "windows"
	if runtime.GOOS == "darwin" {
		platform = "macos"
	}
	result, err := check(r, PublicKey, platform, origin, channel)
	if err == nil {
		t := &s.transfer
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.cancel != nil || t.installing {
			return Result{}, busy
		}
		t.clear()
		t.offer = result
	}
	return result, err
}

func check(current Release, key, platform, origin, channel string) (Result, error) {
	if channel != "stable" && channel != "beta" {
		return Result{}, invalid
	}
	var failures []string
	for _, src := range sources {
		if origin != "auto" && origin != src.name {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		result, err := src.latest(ctx, current, key, platform, channel == "beta")
		cancel()
		if err == nil || err == invalid {
			return result, err
		}
		if origin != "auto" {
			return Result{}, err
		}
		label := "GitHub"
		if src.name == "gitee" {
			label = "Gitee"
		}
		failures = append(failures, label+"："+err.Error())
	}
	if len(failures) == 0 {
		return Result{}, unavailable
	}
	return Result{}, errors.New(strings.Join(failures, " "))
}

func (s source) latest(ctx context.Context, current Release, key, platform string, beta bool) (Result, error) {
	data, err := fetch(ctx, s.list, 4<<20)
	if err != nil {
		return Result{}, err
	}
	type entry struct {
		Tag   string `json:"tag_name"`
		Draft bool   `json:"draft"`
	}
	var releases []entry
	if json.Unmarshal(data, &releases) != nil {
		return Result{}, unavailable
	}
	// Only use tags for discovery. Fetch the most recent entry per channel
	// from the configured repository, never URLs supplied by the listing.
	slices.SortStableFunc(releases, func(a, b entry) int {
		return semver.Compare(b.Tag, a.Tag)
	})
	seen := map[string]bool{}
	var best Result
	found := false
	for _, entry := range releases {
		if entry.Draft || !strings.HasPrefix(entry.Tag, "v") {
			continue
		}
		v, err := Parse(entry.Tag[1:], "1")
		if err != nil || seen[v.Channel] || (!beta && v.Channel == "beta") {
			continue
		}
		seen[v.Channel] = true
		base := s.home + "/releases/download/" + entry.Tag + "/"
		raw, err := fetch(ctx, base+"latest.json", 256<<10)
		if err == missing {
			continue
		}
		if err != nil {
			return Result{}, err
		}
		sig, err := fetch(ctx, base+"latest.json.sig", 1024)
		if err != nil {
			return Result{}, err
		}
		m, err := VerifyManifest(key, raw, sig)
		if err != nil || m.Version != v.Version {
			return Result{}, invalid
		}
		found = true
		if !m.NewerThan(current, beta) || m.Build <= best.Build {
			continue
		}
		name := "H-Reader-" + entry.Tag + "-Windows-x64-Setup.exe"
		arch := "amd64"
		if platform == "macos" {
			name = "H-Reader-" + entry.Tag + "-macOS-arm64.app.zip"
			arch = "arm64"
		}
		best = Result{}
		for _, a := range m.Artifacts {
			if a.Platform != platform || a.Arch != arch || a.Name != name || a.Size <= 0 {
				continue
			}
			if _, err := hex.DecodeString(a.SHA256); err != nil || len(a.SHA256) != 64 {
				return Result{}, invalid
			}
			for _, url := range a.URLs {
				if url == base+name {
					best = Result{ticket{raw, sig}, m.Version, m.Build, m.Notes, a.Size, s.home + "/releases/tag/" + entry.Tag, url, s.name}
				}
			}
		}
		if best.Build == 0 {
			return Result{}, invalid
		}
	}
	if !found {
		return Result{}, missing
	}
	return best, nil
}
