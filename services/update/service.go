package update

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"runtime"
	"slices"
	"strings"
	"time"

	"golang.org/x/mod/semver"
	"golang.org/x/net/html"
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
	assetAPI string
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

const assetPrefix = "https://api.github.com/repos/YxMingY/H-Reader/releases/assets/"

func request(ctx context.Context, url string, follow bool) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, unavailable
	}
	req.Header.Set("User-Agent", "H-Reader-Update")
	if strings.HasPrefix(url, assetPrefix) {
		req.Header.Set("Accept", "application/octet-stream")
	}
	if follow {
		return client.Do(req)
	}
	// Gitee redirects the tag page again to a source archive.
	first := &http.Client{Transport: client.Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return first.Do(req)
}

func networkError(err error) error {
	var e net.Error
	if errors.As(err, &e) && e.Timeout() {
		return errors.New("请求超时。")
	}
	if errors.Is(err, unavailable) {
		return unavailable
	}
	return errors.New("网络连接失败。")
}

func responseError(res *http.Response) error {
	if res.StatusCode == 404 {
		return missing
	}
	if res.StatusCode == 403 || res.StatusCode == 429 {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 1024))
		if res.StatusCode == 429 || res.Header.Get("X-RateLimit-Remaining") == "0" || strings.Contains(strings.ToLower(string(body)), "rate limit") {
			return errors.New("请求已被限流，请稍后重试。")
		}
	}
	return fmt.Errorf("服务器返回 HTTP %d。", res.StatusCode)
}

func fetch(ctx context.Context, url string, limit int64) ([]byte, error) {
	res, err := request(ctx, url, true)
	if err != nil {
		return nil, networkError(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, responseError(res)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, networkError(err)
	}
	if int64(len(data)) > limit {
		return nil, errors.New("响应内容过大。")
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
		result, err := src.latest(current, key, platform, channel == "beta")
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

type entry struct {
	Tag    string `json:"tag_name"`
	Draft  bool   `json:"draft"`
	Assets []struct {
		Name string
		ID   int64
	} `json:"assets"`
}

func (e entry) asset(name string) string {
	for _, a := range e.Assets {
		if a.Name == name && a.ID > 0 {
			return fmt.Sprintf("%s%d", assetPrefix, a.ID)
		}
	}
	return ""
}

func (s source) listing(ctx context.Context) ([]entry, error) {
	data, err := fetch(ctx, s.list, 4<<20)
	if err != nil {
		return nil, err
	}
	var releases []entry
	if json.Unmarshal(data, &releases) != nil {
		return nil, errors.New("无法解析发布列表。")
	}
	return releases, nil
}

func (s source) webReleases(ctx context.Context, beta bool) ([]entry, error) {
	base := s.home + "/releases"
	if !beta {
		res, err := request(ctx, base+"/latest", false)
		if err != nil {
			return nil, networkError(err)
		}
		defer res.Body.Close()
		if res.StatusCode >= 400 {
			return nil, responseError(res)
		}
		target, err := res.Location()
		if err == nil && res.StatusCode >= 300 {
			tag, ok := strings.CutPrefix(target.String(), base+"/tag/v")
			v, err := Parse(tag, "1")
			if ok && err == nil && v.Channel == "stable" {
				return []entry{{Tag: "v" + tag}}, nil
			}
		}
		return nil, errors.New("无法识别正式版跳转地址。")
	}
	data, err := fetch(ctx, base, 4<<20)
	if err != nil {
		return nil, err
	}
	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	var releases []entry
	var stable, preview bool
	for n := range doc.Descendants() {
		if n.Type != html.ElementNode || n.Data != "div" {
			continue
		}
		var class, tag string
		for _, attr := range n.Attr {
			switch attr.Key {
			case "class":
				class = attr.Val
			case "data-tag":
				tag = attr.Val
			}
		}
		if !slices.Contains(strings.Fields(class), "release-tag-item") || !strings.HasPrefix(tag, "v") {
			continue
		}
		v, err := Parse(tag[1:], "1")
		if err != nil {
			continue
		}
		stable = stable || v.Channel == "stable"
		preview = preview || v.Channel == "beta"
		releases = append(releases, entry{Tag: tag})
	}
	// A paginated page can omit one channel. Consult the API in that case.
	if !stable || !preview {
		return nil, errors.New("发布页缺少正式版或测试版标签。")
	}
	return releases, nil
}

func (s source) latest(current Release, key, platform string, beta bool) (Result, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var releases []entry
	var err error
	github := s.name == "github"
	if github {
		releases, err = s.listing(ctx)
		if err != nil {
			return Result{}, err
		}
	} else {
		releases, err = s.webReleases(ctx, beta)
	}
	var result Result
	if err == nil {
		result, err = s.resolve(ctx, releases, current, key, platform, beta, github)
	}
	if err == nil || err == invalid {
		return result, err
	}
	cancel()
	fallback, stop := context.WithTimeout(context.Background(), 8*time.Second)
	defer stop()
	primary := err
	if !github {
		releases, err = s.listing(fallback)
		if err != nil {
			return Result{}, fmt.Errorf("网页：%v API：%w", primary, err)
		}
	}
	result, err = s.resolve(fallback, releases, current, key, platform, beta, false)
	if err != nil && err != invalid && err != primary {
		return Result{}, fmt.Errorf("首选路径：%v 备用路径：%w", primary, err)
	}
	return result, err
}

func (s source) resolve(ctx context.Context, releases []entry, current Release, key, platform string, beta, useAPI bool) (Result, error) {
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
		manifest, signature := base+"latest.json", base+"latest.json.sig"
		if useAPI {
			manifest, signature = entry.asset("latest.json"), entry.asset("latest.json.sig")
			if manifest == "" || signature == "" {
				return Result{}, missing
			}
		}
		raw, err := fetch(ctx, manifest, 256<<10)
		if err == missing && !useAPI {
			continue
		}
		if err != nil {
			return Result{}, err
		}
		sig, err := fetch(ctx, signature, 1024)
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
					best = Result{ticket: ticket{raw, sig}, Version: m.Version, Build: m.Build, Notes: m.Notes, Size: a.Size, Page: s.home + "/releases/tag/" + entry.Tag, Download: url, Source: s.name}
					if s.name == "github" && platform == "windows" {
						best.assetAPI = entry.asset(name)
					}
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
