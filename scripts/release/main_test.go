package main

import (
	"crypto/ed25519"
	"encoding/xml"
	"hreader/services/update"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func rejects(t *testing.T, fn func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Error("expected rejection")
		}
	}()
	fn()
}

func TestPublish(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HREADER_KEY_DIR", filepath.Join(dir, "keys"))
	keygen()
	rejects(t, keygen)
	pub := string(read(filepath.Join(keydir(), "public.key")))
	pub = pub[:len(pub)-1]
	macPub, macKey, err := ed25519.GenerateKey(nil)
	check(err)
	r := receipt{Release: update.Release{Version: "1.2.3-beta", Build: 300, Channel: "beta"}, Commit: "abc", PublicKey: pub, SparkleKey: b64.EncodeToString(macPub)}
	root := filepath.Join(dir, "v1.2.3-beta")
	win := filepath.Join(root, "windows", "amd64")
	mac := filepath.Join(root, "macos", "arm64")
	check(os.MkdirAll(win, 0700))
	check(os.MkdirAll(mac, 0700))
	exe := filepath.Join(win, "H-Reader-v1.2.3-beta-Windows-x64-Setup.exe")
	save(exe, []byte("win"), 0600)
	save(filepath.Join(mac, "H-Reader-v1.2.3-beta-macOS-arm64.app.zip"), []byte("mac"), 0600)
	record(win, r)
	record(mac, r)
	sign := func(path, _ string) string { return b64.EncodeToString(ed25519.Sign(macKey, read(path))) }
	rejects(t, func() { publish(root, r, func(string, string) string { return "invalid" }) })
	check(os.WriteFile(exe, []byte("bad"), 0600))
	rejects(t, func() { publish(root, r, sign) })
	check(os.WriteFile(exe, []byte("win"), 0600))
	publish(root, r, sign)
	base := filepath.Join(root, "updates")
	data := read(filepath.Join(base, "latest.json"))
	sig := read(filepath.Join(base, "latest.json.sig"))
	m, err := update.VerifyManifest(pub, data, sig)
	if err != nil || len(m.Artifacts) != 2 || m.Release != r.Release {
		t.Fatal(m, err)
	}
	if _, err := update.VerifyManifest(r.SparkleKey, data, sig); err == nil {
		t.Error("wrong key")
	}
	if _, err := update.VerifyManifest(pub, append(data, ' '), sig); err == nil {
		t.Error("tampering")
	}
	var feed struct {
		Version string `xml:"channel>item>version"`
		Channel string `xml:"channel>item>channel"`
	}
	check(xml.Unmarshal(read(filepath.Join(base, "appcast.xml")), &feed))
	for index, file := range []string{"appcast.xml", "appcast-gitee.xml"} {
		var item struct {
			Enclosure struct {
				URL       string `xml:"url,attr"`
				Signature string `xml:"edSignature,attr"`
			} `xml:"channel>item>enclosure"`
		}
		check(xml.Unmarshal(read(filepath.Join(base, file)), &item))
		if item.Enclosure.URL != m.Artifacts[1].URLs[index] || !strings.HasSuffix(item.Enclosure.URL, ".app.zip") {
			t.Fatal(file, item)
		}
		check(update.VerifySignature(r.SparkleKey, []byte("mac"), []byte(item.Enclosure.Signature)))
	}
	if feed.Version != "300" || feed.Channel != "beta" {
		t.Fatal(feed)
	}
	rejects(t, func() { publish(root, r, sign) })
}
