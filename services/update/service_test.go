package update

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCheckSignedReleases(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	key := base64.StdEncoding.EncodeToString(pub)
	original := client
	t.Cleanup(func() { client = original })
	emptyList := false
	offline, badSig, badURL := false, false, false
	apiAssets, limit, web := false, false, false
	var paths []string
	client = &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		url := r.URL.String()
		paths = append(paths, url)
		if offline && strings.Contains(url, "github.com") {
			return nil, unavailable
		}
		data := []byte(`[{"tag_name":"v1.0.2"},{"tag_name":"v1.2.0-beta.2"},{"tag_name":"v2.0.0","draft":true},{"tag_name":"v1.2.0-beta.10"},{"tag_name":"v1.1.0"}]`)
		switch {
		case apiAssets && strings.Contains(url, "per_page"):
			data = []byte(`[{"tag_name":"v1.1.0","assets":[{"name":"latest.json","id":1},{"name":"latest.json.sig","id":2},{"name":"H-Reader-v1.1.0-Windows-x64-Setup.exe","id":3}]}]`)
		case strings.HasPrefix(url, assetPrefix):
			if r.Header.Get("Accept") != "application/octet-stream" {
				t.Fatal("missing asset header")
			}
			if limit {
				return &http.Response{StatusCode: 403, Body: io.NopCloser(strings.NewReader("403 Forbidden (Rate Limit Exceeded)"))}, nil
			}
			if url == assetPrefix+"2" {
				url += ".sig"
			}
		case web && strings.HasSuffix(url, "/releases/latest"):
			return &http.Response{Request: r, StatusCode: 302, Header: http.Header{"Location": {"/xming-kaede/hreader/releases/tag/v1.1.0"}}, Body: http.NoBody}, nil
		case web && strings.HasSuffix(url, "/releases"):
			data = []byte(`<div class="release-tag-item" data-tag="v1.1.0"></div><div data-tag="v1.2.0-beta.10" class="release-tag-item"></div>`)
		}
		if emptyList {
			data = []byte("[]")
		} else if !strings.Contains(url, "per_page") && !strings.HasSuffix(url, "/releases") {
			if strings.Contains(url, "/v1.0.2/") || strings.Contains(url, "/v1.2.0-beta.2/") {
				t.Fatalf("requested obsolete release %s", url)
			}
			rel := Release{"1.1.0", 200, "stable"}
			if strings.Contains(url, "beta") {
				rel = Release{"1.2.0-beta.10", 201, "beta"}
			}
			tag := "v" + rel.Version
			name := "H-Reader-" + tag + "-Windows-x64-Setup.exe"
			var urls []string
			for _, s := range sources {
				urls = append(urls, s.home+"/releases/download/"+tag+"/"+name)
			}
			if badURL {
				urls = []string{"https://example.org/other"}
			}
			m := Manifest{Release: rel, Notes: "更新说明", Artifacts: []Artifact{{"windows", "amd64", name, 128, strings.Repeat("a", 64), urls}}}
			data, _ = json.Marshal(m)
			if strings.HasSuffix(url, ".sig") {
				if badSig {
					data = append(data, ' ')
				}
				data = []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(priv, data)))
			}
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(data)))}, nil
	})}
	current := Release{"1.0.0", 199, "stable"}
	result, err := check(current, key, "windows", "auto", "stable")
	if err != nil || result.Build != 200 || result.Notes != "更新说明" {
		t.Fatal(result, err)
	}
	offline = true
	result, err = check(current, key, "windows", "auto", "stable")
	if err != nil || result.Build != 200 || result.Source != "gitee" {
		t.Fatal(result, err)
	}
	emptyList = true
	if _, err := check(current, key, "windows", "auto", "stable"); err == nil || !strings.Contains(err.Error(), "GitHub："+unavailable.Error()) || !strings.Contains(err.Error(), "Gitee：") || !strings.Contains(err.Error(), missing.Error()) {
		t.Fatal("expected both source errors", err)
	}
	emptyList = false
	result, err = check(current, key, "windows", "auto", "beta")
	if err != nil || result.Build != 201 || result.Source != "gitee" {
		t.Fatal(result, err)
	}
	current.Build = 201
	if r, err := check(current, key, "windows", "gitee", "beta"); err != nil || r.Build != 0 {
		t.Fatal(r, err)
	}
	current.Build = 199
	offline = false
	badSig = true
	if _, err := check(current, key, "windows", "auto", "beta"); err != invalid {
		t.Fatal("accepted tampering", err)
	}
	badSig = false
	badURL = true
	if _, err := check(current, key, "windows", "auto", "beta"); err != invalid {
		t.Fatal("accepted external URL", err)
	}

	badURL = false
	apiAssets = true
	paths = nil
	result, err = check(current, key, "windows", "github", "stable")
	if err != nil || result.assetAPI != assetPrefix+"3" || len(paths) != 3 || paths[2] != assetPrefix+"2" {
		t.Fatal(paths, err)
	}
	badSig = true
	paths = nil
	if _, err = check(current, key, "windows", "auto", "stable"); err != invalid || len(paths) != 3 {
		t.Fatal("retried invalid signature", paths, err)
	}
	badSig = false
	limit = true
	paths = nil
	result, err = check(current, key, "windows", "github", "stable")
	if err != nil || result.Build != 200 || len(paths) != 4 || !strings.HasPrefix(paths[2], sources[0].home+"/releases/download/") {
		t.Fatal(paths, err)
	}
	web = true
	for channel, want := range map[string]int{"stable": 200, "beta": 201} {
		paths = nil
		result, err = check(current, key, "windows", "gitee", channel)
		if err != nil || result.Build != want || strings.Contains(strings.Join(paths, " "), "per_page") {
			t.Fatal(paths, err)
		}
	}
}

func TestGiteeRateLimit(t *testing.T) {
	original := client
	t.Cleanup(func() { client = original })
	client = &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/latest") {
			return nil, context.DeadlineExceeded
		}
		if r.Context().Err() != nil || r.URL.String() != sources[1].list {
			t.Fatal("invalid fallback", r.URL)
		}
		return &http.Response{StatusCode: 403, Body: io.NopCloser(strings.NewReader("403 Forbidden (Rate Limit Exceeded)"))}, nil
	})}
	_, err := check(Release{}, "", "windows", "gitee", "stable")
	if err == nil || !strings.Contains(err.Error(), "超时") || !strings.Contains(err.Error(), "限流") {
		t.Fatal(err)
	}
}
