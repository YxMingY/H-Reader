package update

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckReleaseChannelsAndAssets(t *testing.T) {
	makeAsset := func(tag, suffix string) asset {
		return asset{
			Name:   "H-Reader-" + tag + suffix,
			Digest: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte("installer"))),
			Size:   9,
		}
	}
	releases := []release{
		{Tag: "v5.0.0", Draft: true},
		{Tag: "v1.2.0-beta.10", Prerelease: true, Assets: []asset{
			makeAsset("v1.2.0-beta.10", "-Windows-x64.exe"),
			makeAsset("v1.2.0-beta.10", "-macOS-arm64.dmg"),
			makeAsset("v1.2.0-beta.10", "-Windows-x64-Setup.exe"),
		}},
		{Tag: "v1.2.0-beta.9", Prerelease: true},
		{Tag: "v1.1.0", Assets: []asset{
			makeAsset("v1.1.0", "-Windows-x64-Setup.exe"),
		}},
		{Tag: "v9.0.0-beta.1/invalid", Prerelease: true},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(releases)
	}))
	defer server.Close()

	for _, tt := range []struct {
		name, current, kind, version, file string
	}{
		{"stable", "1.0.2", "windows-setup", "v1.1.0", "H-Reader-v1.1.0-Windows-x64-Setup.exe"},
		{"beta numerical order", "1.2.0-beta.9", "windows-setup", "v1.2.0-beta.10", "H-Reader-v1.2.0-beta.10-Windows-x64-Setup.exe"},
		{"portable", "1.2.0-beta.9", "windows-portable", "v1.2.0-beta.10", "H-Reader-v1.2.0-beta.10-Windows-x64.exe"},
		{"missing architecture", "1.2.0-beta.9", "mac-amd64", "v1.2.0-beta.10", ""},
		{"already current", "1.2.0-beta.10", "windows-setup", "", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			service := &Service{version: tt.current, client: server.Client(), target: target{kind: tt.kind},
				sources: []releaseSource{{name: "GitHub", api: server.URL, repository: server.URL}}}
			got := service.Check(context.Background())
			var selected string
			if len(service.selected) != 0 {
				selected = service.selected[0].asset.Name
			}
			if got.CurrentVersion != tt.current || got.Error != "" || got.Version != tt.version ||
				got.CanInstall != (tt.file != "") || selected != tt.file {
				t.Fatalf("unexpected update status: %+v; selected %+v", got, service.selected)
			}
		})
	}

}

func TestCheckUpgradesBetaToStable(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]release{{Tag: "v1.2.0"}, {Tag: "v1.3.0", Draft: true}})
	}))
	defer server.Close()
	service := &Service{version: "v1.2.0-beta.10", client: server.Client(),
		sources: []releaseSource{{name: "GitHub", api: server.URL, repository: server.URL}}}
	if got := service.Check(context.Background()); got.Version != "v1.2.0" || got.Error != "" {
		t.Fatalf("expected stable release after beta: %+v", got)
	}
}

func TestInstallRejectsCorruptedPackage(t *testing.T) {
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte("trusted")))
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		const want = "https://github.com/YxMingY/H-Reader/releases/download/v1.2.0/H-Reader-v1.2.0-Windows-x64-Setup.exe"
		if req.URL.String() != want {
			t.Fatalf("download URL = %s, want %s", req.URL, want)
		}
		recorder := httptest.NewRecorder()
		_, _ = recorder.WriteString("altered")
		return recorder.Result(), nil
	})
	service := &Service{
		version: "1.1.0", client: &http.Client{Transport: transport}, selectedTag: "v1.2.0",
		selected: []downloadOption{{
			source: releaseSource{name: "GitHub", repository: "https://github.com/YxMingY/H-Reader"},
			tag:    "v1.2.0",
			asset:  asset{Name: "H-Reader-v1.2.0-Windows-x64-Setup.exe", Digest: digest, Size: 7},
		}},
	}
	err := service.Install(context.Background(), service.selectedTag)
	if err == nil || !strings.Contains(err.Error(), "安装包校验失败") || service.prepared {
		t.Fatalf("corrupted installer was accepted: %v", err)
	}
}

func TestCheckBothSources(t *testing.T) {
	for _, tt := range []struct {
		name, github, gitee, version, preferred string
		options                                 int
	}{
		{"same release", "v1.2.0", "v1.2.0", "v1.2.0", "GitHub", 2},
		{"newer on Gitee", "v1.2.0", "v1.3.0", "v1.3.0", "Gitee", 1},
		{"newer on GitHub", "v1.3.0", "v1.2.0", "v1.3.0", "GitHub", 1},
		{"GitHub unavailable", "", "v1.2.0", "v1.2.0", "Gitee", 1},
		{"Gitee unavailable", "v1.2.0", "", "v1.2.0", "GitHub", 1},
		{"both unavailable", "", "", "", "", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			service := New("1.1.0", "")
			service.target = target{kind: "windows-setup"}
			service.client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
				tag := tt.gitee
				isGitHub := req.URL.Host == "api.github.com"
				if isGitHub {
					tag = tt.github
				}
				recorder := httptest.NewRecorder()
				if tag == "" {
					recorder.WriteHeader(http.StatusServiceUnavailable)
					return recorder.Result(), nil
				}
				file := asset{Name: "H-Reader-" + tag + "-Windows-x64-Setup.exe"}
				if isGitHub {
					file.Digest = fmt.Sprintf("sha256:%x", sha256.Sum256([]byte("installer")))
					file.Size = 9
				}
				_ = json.NewEncoder(recorder).Encode([]release{{Tag: tag, Assets: []asset{file, {Name: "SHA256SUMS.txt"}}}})
				return recorder.Result(), nil
			})
			got := service.Check(context.Background())
			if len(service.selected) != tt.options || got.Version != tt.version || got.CanInstall != (tt.options > 0) ||
				(got.Error != "") != (tt.github == "" && tt.gitee == "") {
				t.Fatalf("unexpected check result: %+v, %d options", got, len(service.selected))
			}
			if tt.options > 0 && service.selected[0].source.name != tt.preferred {
				t.Fatalf("expected %s first, got %s", tt.preferred, service.selected[0].source.name)
			}
		})
	}
}

func TestDownloadFallsBackToVerifiedGiteeAsset(t *testing.T) {
	const tag = "v1.2.0"
	const filename = "H-Reader-v1.2.0-Windows-x64-Setup.exe"
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte("trusted")))
	for _, failChecksum := range []bool{false, true} {
		service := New("1.1.0", "")
		service.selected = []downloadOption{
			{source: service.sources[0], tag: tag, asset: asset{Name: filename, Digest: "sha256:" + digest, Size: 7}},
			{source: service.sources[1], tag: tag, asset: asset{Name: filename}, manifests: []string{"SHA256SUMS-Windows-x64.txt"}},
		}
		var requests []string
		service.client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			requests = append(requests, req.URL.String())
			recorder := httptest.NewRecorder()
			switch {
			case req.URL.Host == "github.com":
				_, _ = recorder.WriteString("altered")
			case strings.HasSuffix(req.URL.Path, ".txt"):
				_, _ = fmt.Fprintf(recorder, "%s  another-setup.exe\r\n", digest)
				if !failChecksum {
					_, _ = fmt.Fprintf(recorder, "%s *%s\r\n", strings.ToUpper(digest), filename)
				}
			default:
				_, _ = recorder.WriteString("trusted")
			}
			return recorder.Result(), nil
		})
		dir := t.TempDir()
		path, gotDigest, err := service.downloadUpdate(context.Background(), dir)
		if failChecksum {
			if err == nil || len(requests) != 2 {
				t.Fatalf("Gitee package without a matching checksum was fetched: %v, %v", requests, err)
			}
			continue
		}
		if err != nil || gotDigest != "sha256:"+digest || len(requests) != 3 {
			t.Fatalf("mirror failed: %v, %q, %v", requests, gotDigest, err)
		}
		if contents, err := os.ReadFile(path); err != nil || string(contents) != "trusted" {
			t.Fatalf("expected verified Gitee payload, got %q, %v", contents, err)
		}
	}
}

func TestReplaceExecutable(t *testing.T) {
	dir := t.TempDir()
	artifact := filepath.Join(dir, "new.bin")
	destination := filepath.Join(dir, "installed.exe")
	for path, contents := range map[string]string{artifact: "new", destination: "old"} {
		if err := os.WriteFile(path, []byte(contents), 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := replaceExecutable(artifact, destination); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(destination)
	if err != nil || string(data) != "new" {
		t.Fatalf("installed contents = %q, error = %v", data, err)
	}
	if err := replaceExecutable(filepath.Join(dir, "missing"), destination); err == nil {
		t.Fatal("missing update should fail")
	}
	data, err = os.ReadFile(destination)
	if err != nil || string(data) != "new" {
		t.Fatalf("failed update changed the installed file: %q, %v", data, err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
