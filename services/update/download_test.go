package update

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
)

func TestWindowsTransfer(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	key, version, build, original := PublicKey, Version, Build, client
	t.Cleanup(func() { PublicKey, Version, Build, client = key, version, build, original })
	PublicKey = base64.StdEncoding.EncodeToString(pub)
	Version, Build = "1.0.0", "100"
	root := t.TempDir()
	t.Setenv("TMPDIR", root)
	t.Setenv("TMP", root)
	t.Setenv("TEMP", root)
	size, hash, _ := Digest(strings.NewReader("valid"))
	a := Artifact{Platform: "windows", Arch: "amd64", Name: "H-Reader-v1.1.0-Windows-x64-Setup.exe", Size: size, SHA256: hash}
	data, _ := json.Marshal(Manifest{Release: Release{"1.1.0", 101, "stable"}, Artifacts: []Artifact{a}})
	sig := []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(priv, data)))
	s := &Service{}
	s.transfer.offer = Result{ticket: ticket{data, sig}, Build: 101, Download: "https://example.org/Setup.exe"}
	body := "valid"
	started := make(chan struct{})
	client = &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() == assetPrefix+"42" {
			if r.Header.Get("Accept") != "application/octet-stream" {
				t.Fatal("missing asset header")
			}
			if body == "fallback" {
				return &http.Response{StatusCode: 429, Body: http.NoBody}, nil
			}
			if body == "interrupted" {
				stream := io.MultiReader(strings.NewReader("va"), iotest.ErrReader(io.ErrUnexpectedEOF))
				return &http.Response{StatusCode: 200, ContentLength: 5, Body: io.NopCloser(stream)}, nil
			}
			if body == "tampered" {
				return &http.Response{StatusCode: 200, ContentLength: -1, Body: io.NopCloser(strings.NewReader("bad!!"))}, nil
			}
		}
		if body == "tampered" {
			t.Fatal("retried corrupt package")
		}
		if body == "fallback" || body == "interrupted" {
			body = "valid"
		}
		switch body {
		case "block":
			close(started)
			<-r.Context().Done()
			return nil, r.Context().Err()
		case "offline":
			return nil, unavailable
		}
		return &http.Response{StatusCode: 200, ContentLength: -1, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	if err := s.download(102); err != invalid {
		t.Fatal("wrong build accepted")
	}
	s.transfer.offer.ticket.Signature = []byte("bad")
	if err := s.download(101); err != invalid {
		t.Fatal("bad signature accepted")
	}
	s.transfer.offer.ticket.Signature = sig
	if err := s.download(101); err != nil {
		t.Fatal(err)
	}
	dir := s.transfer.ready
	b, err := os.ReadFile(filepath.Join(dir, "Setup.exe"))
	if err != nil || string(b) != "valid" || s.Progress() != 5 {
		t.Fatal(err, s.Progress())
	}
	s.CancelDownload()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("stale package")
	}
	s.transfer.offer.assetAPI = assetPrefix + "42"
	for _, scenario := range []string{"fallback", "interrupted"} {
		body = scenario
		if err := s.download(101); err != nil || body != "valid" || s.Progress() != 5 {
			t.Fatal(scenario, err, body, s.Progress())
		}
		s.CancelDownload()
	}
	body = "tampered"
	if err := s.download(101); err != corrupt {
		t.Fatal(err)
	}
	for _, body = range []string{"shorter", "bad!!", "x", "offline"} {
		if err := s.download(101); err == nil || s.transfer.ready != "" {
			t.Fatal(body, err)
		}
	}
	body = "block"
	done := make(chan error, 1)
	go func() { done <- s.download(101) }()
	<-started
	if err := s.download(101); err != busy {
		t.Fatal(err)
	}
	s.CancelDownload()
	if err := <-done; err != context.Canceled {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) > 0 {
		t.Fatal("temporary files remain", entries, err)
	}
}
