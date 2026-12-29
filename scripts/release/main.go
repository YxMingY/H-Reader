// Command release prepares and signs H-Reader update metadata.
package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hreader/services/update"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

var b64 = base64.StdEncoding

func check(err error) {
	if err != nil {
		panic(err)
	}
}
func read(path string) []byte { b, err := os.ReadFile(path); check(err); return b }
func encode(v any) []byte {
	b, err := json.MarshalIndent(v, "", "  ")
	check(err)
	return append(b, '\n')
}
func save(path string, b []byte, mode os.FileMode) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	check(err)
	_, err = f.Write(b)
	closeErr := f.Close()
	check(err)
	check(closeErr)
}
func keydir() string {
	if d := os.Getenv("HREADER_KEY_DIR"); d != "" {
		if !filepath.IsAbs(d) {
			panic("use an absolute key directory")
		}
		return d
	}
	home, err := os.UserHomeDir()
	check(err)
	return filepath.Join(home, ".config", "hreader-release")
}
func keygen() {
	d := keydir()
	check(os.MkdirAll(d, 0700))
	if _, err := os.Lstat(filepath.Join(d, "public.key")); !errors.Is(err, os.ErrNotExist) {
		panic("public.key already exists or is inaccessible")
	}
	pub, priv, err := ed25519.GenerateKey(nil)
	check(err)
	save(filepath.Join(d, "private.key"), []byte(b64.EncodeToString(priv.Seed())+"\n"), 0600)
	save(filepath.Join(d, "public.key"), []byte(b64.EncodeToString(pub)+"\n"), 0644)
}
func privateKey(pub string) ed25519.PrivateKey {
	path := filepath.Join(keydir(), "private.key")
	info, err := os.Lstat(path)
	check(err)
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		panic("private.key must be a private regular file (chmod 600)")
	}
	seed, err := b64.DecodeString(strings.TrimSpace(string(read(path))))
	check(err)
	if len(seed) != ed25519.SeedSize {
		panic("invalid signing seed")
	}
	priv := ed25519.NewKeyFromSeed(seed)
	if pub != b64.EncodeToString(priv.Public().(ed25519.PublicKey)) {
		panic("signing key does not match embedded public key")
	}
	return priv
}

type receipt struct {
	update.Release
	Commit, PublicKey, SparkleKey string
	Files                         map[string]string
}

func digest(path string) (int64, string) {
	f, err := os.Open(path)
	check(err)
	defer f.Close()
	n, d, err := update.Digest(f)
	check(err)
	if n == 0 {
		panic("empty artifact: " + path)
	}
	return n, d
}

func record(dir string, r receipt) {
	files, err := filepath.Glob(filepath.Join(dir, "H-Reader-*"))
	check(err)
	r.Files = map[string]string{}
	for _, path := range files {
		_, d := digest(path)
		r.Files[filepath.Base(path)] = d
	}
	save(filepath.Join(dir, "build.json"), encode(r), 0644)
}

func artifact(dir, name, platform, arch string, r receipt) update.Artifact {
	var got receipt
	check(json.Unmarshal(read(filepath.Join(dir, "build.json")), &got))
	if got.Release != r.Release || got.Commit != r.Commit || got.PublicKey != r.PublicKey || got.SparkleKey != r.SparkleKey {
		panic("inconsistent release metadata: " + dir)
	}
	n, d := digest(filepath.Join(dir, name))
	if got.Files[name] != d {
		panic("artifact changed after packaging: " + name)
	}
	suffix := "/releases/download/v" + r.Version + "/" + name
	return update.Artifact{Platform: platform, Arch: arch, Name: name, Size: n, SHA256: d, URLs: []string{
		"https://github.com/YxMingY/H-Reader" + suffix,
		"https://gitee.com/xming-kaede/hreader" + suffix,
	}}
}

var signatureRE = regexp.MustCompile(`sparkle:edSignature="([A-Za-z0-9+/=]+)"`)

func sparkleSignature(path, _ string) string {
	out, err := exec.Command("sign_update", path).Output()
	check(err)
	m := signatureRE.FindSubmatch(out)
	if m == nil {
		panic("missing Sparkle signature")
	}

	return string(m[1])
}

func feed(r update.Release, a update.Artifact, sig string, mirror int) []byte {
	channel := ""
	if r.Channel == "beta" {
		channel = "<sparkle:channel>beta</sparkle:channel>"
	}
	// Version, URL and signature contain only validated release and base64 characters.
	return []byte(fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<rss version="2.0" xmlns:sparkle="http://www.andymatuschak.org/xml-namespaces/sparkle">
 <channel><title>H-Reader macOS arm64</title>
  <item>
   <title>H-Reader %s</title>
   <sparkle:version>%d</sparkle:version>
   <sparkle:shortVersionString>%s</sparkle:shortVersionString>
   %s
   <sparkle:minimumSystemVersion>12.0</sparkle:minimumSystemVersion>
   <enclosure url="%s" length="%d" type="application/octet-stream" sparkle:edSignature="%s"/>
  </item>
 </channel>
</rss>
`, r.Version, r.Build, r.Version, channel, a.URLs[mirror], a.Size, sig))
}

func publish(root string, r receipt, sign func(string, string) string) {
	priv := privateKey(r.PublicKey)
	previous, err := filepath.Glob(filepath.Join(filepath.Dir(root), "*", "updates", "latest.json"))
	check(err)
	for _, path := range previous {
		old, err := update.VerifyManifest(r.PublicKey, read(path), read(path+".sig"))
		check(err)
		if old.Build >= r.Build {
			panic(fmt.Sprintf("build must exceed %d (%s)", old.Build, path))
		}
	}
	_, err = update.Key(r.SparkleKey)
	check(err)
	prefix := "H-Reader-v" + r.Version
	macDir := filepath.Join(root, "macos", "arm64")
	win := artifact(filepath.Join(root, "windows", "amd64"), prefix+"-Windows-x64-Setup.exe", "windows", "amd64", r)
	mac := artifact(macDir, prefix+"-macOS-arm64.app.zip", "macos", "arm64", r)
	notes := ""
	if path := os.Getenv("HREADER_RELEASE_NOTES"); path != "" {
		notes = strings.TrimSpace(string(read(path)))
		if len(notes) > 32768 {
			panic("release notes exceed 32 KiB")
		}
	}
	data := encode(update.Manifest{Notes: notes, Release: r.Release, Commit: r.Commit, Artifacts: []update.Artifact{win, mac}})
	sig := []byte(b64.EncodeToString(ed25519.Sign(priv, data)) + "\n")
	_, err = update.VerifyManifest(r.PublicKey, data, sig)
	check(err)
	zip := filepath.Join(macDir, mac.Name)
	sparkle := sign(zip, r.SparkleKey)
	check(update.VerifySignature(r.SparkleKey, read(zip), []byte(sparkle)))
	_, hash := digest(zip)
	if hash != mac.SHA256 {
		panic("archive changed during signing")
	}
	out := filepath.Join(root, "updates")
	if _, err := os.Lstat(out); !errors.Is(err, os.ErrNotExist) {
		panic("updates already exists or is inaccessible")
	}
	tmp, err := os.MkdirTemp(root, ".updates-")
	check(err)
	defer os.RemoveAll(tmp)
	save(filepath.Join(tmp, "latest.json"), data, 0644)
	save(filepath.Join(tmp, "latest.json.sig"), sig, 0644)
	save(filepath.Join(tmp, "appcast.xml"), feed(r.Release, mac, sparkle, 0), 0644)
	save(filepath.Join(tmp, "appcast-gitee.xml"), feed(r.Release, mac, sparkle, 1), 0644)
	check(os.Rename(tmp, out))
}

func main() {
	defer func() {
		if v := recover(); v != nil {
			log.Fatal(v)
		}
	}()
	args := os.Args[1:]
	if len(args) == 1 && args[0] == "keygen" {
		keygen()
		return
	}
	if len(args) != 7 {
		panic("usage: release keygen | (check|record|publish) DIR VERSION BUILD COMMIT PUBLIC_KEY SPARKLE_KEY")
	}
	rel, err := update.Parse(args[2], args[3])
	check(err)
	r := receipt{Release: rel, Commit: args[4], PublicKey: args[5], SparkleKey: args[6]}
	for _, key := range []string{r.PublicKey, r.SparkleKey} {
		if key != "" {
			_, err := update.Key(key)
			check(err)
		}
	}
	switch args[0] {
	case "check":
		return
	case "windows":
		var info map[string]map[string]json.RawMessage
		check(json.Unmarshal(read(args[1]), &info))
		fixed := strings.Split(rel.Version, "-")[0] + "." + args[3]
		info["fixed"]["file_version"] = encode(fixed)
		var values map[string]string
		check(json.Unmarshal(info["info"]["0409"], &values))
		values["ProductVersion"] = rel.Version
		info["info"]["0409"] = encode(values)
		check(os.WriteFile(args[1], encode(info), 0644))
	case "record":
		record(args[1], r)
	case "publish":
		publish(args[1], r, sparkleSignature)
	default:
		panic("unknown release command")
	}
}
