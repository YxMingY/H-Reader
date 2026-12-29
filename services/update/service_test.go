package update

import (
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
	offline, badSig, badURL := false, false, false
	client = &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		url := r.URL.String()
		if offline && strings.Contains(url, "github.com") {
			return nil, unavailable
		}
		data := []byte(`[{"tag_name":"v2.0.0","draft":true},{"tag_name":"v1.2.0-beta"},{"tag_name":"v1.1.0"}]`)
		if !strings.Contains(url, "per_page") {
			rel := Release{"1.1.0", 200, "stable"}
			if strings.Contains(url, "beta") {
				rel = Release{"1.2.0-beta", 201, "beta"}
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
}
