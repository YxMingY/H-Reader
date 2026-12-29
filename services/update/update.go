// Package update contains the release format shared by the publisher and reader.
package update

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
)

// Set by package-release.sh. Local builds have no trusted update source.
var (
	Version   = "dev"
	Build     = "0"
	PublicKey string
)

type Release struct {
	Version string `json:"version"`
	Build   int    `json:"build"`
	Channel string `json:"channel"`
}

var versionRE = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[a-zA-Z0-9-]+(\.[a-zA-Z0-9-]+)*)?$`)

func Parse(version, build string) (Release, error) {
	n, err := strconv.Atoi(build)
	m := versionRE.FindStringSubmatch(version)
	if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != build || m == nil {
		return Release{}, fmt.Errorf("invalid release %q build %q", version, build)
	}
	for _, part := range m[1:4] {
		if _, err := strconv.ParseUint(part, 10, 16); err != nil {
			return Release{}, err
		}
	}
	channel := "stable"
	if m[4] != "" {
		channel = "beta"
	}
	return Release{version, n, channel}, nil
}

func Current() (Release, error) {
	if Version == "dev" && Build == "0" && PublicKey == "" {
		return Release{Version, 0, "dev"}, nil
	}
	if PublicKey != "" {
		if _, err := Key(PublicKey); err != nil {
			return Release{}, err
		}
	}
	return Parse(Version, Build)
}

// Build numbers order releases across both channels, including rebuilds.
func (r Release) NewerThan(current Release, allowBeta bool) bool {
	return r.Build > current.Build && (r.Channel == "stable" || allowBeta && r.Channel == "beta")
}

type Artifact struct {
	Platform string   `json:"platform"`
	Arch     string   `json:"arch"`
	Name     string   `json:"name"`
	Size     int64    `json:"size"`
	SHA256   string   `json:"sha256"`
	URLs     []string `json:"urls"`
}

type Manifest struct {
	Notes string `json:"notes,omitempty"`
	Release
	Commit    string     `json:"commit"`
	Artifacts []Artifact `json:"artifacts"`
}

func Digest(src io.Reader) (int64, string, error) {
	h := sha256.New()
	n, err := io.Copy(h, src)
	return n, fmt.Sprintf("%x", h.Sum(nil)), err
}

var errMismatch = errors.New("update size or SHA-256 mismatch")

func (a Artifact) Verify(src io.Reader) error {
	n, d, err := Digest(src)
	if err != nil {
		return err
	}
	if n <= 0 || n != a.Size || d != a.SHA256 {
		return errMismatch
	}
	return nil
}

func Key(encoded string) (ed25519.PublicKey, error) {
	b, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("invalid Ed25519 public key")
	}
	return b, nil
}

func VerifySignature(key string, data, sig []byte) error {
	pub, err := Key(key)
	if err != nil {
		return err
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sig)))
	if err != nil || !ed25519.Verify(pub, data, raw) {
		return errors.New("invalid Ed25519 signature")
	}
	return nil
}

func VerifyManifest(key string, data, sig []byte) (Manifest, error) {
	var m Manifest
	if err := VerifySignature(key, data, sig); err != nil {
		return m, err
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return Manifest{}, err
	}
	r, err := Parse(m.Version, strconv.Itoa(m.Build))
	if err != nil || r != m.Release || len(m.Artifacts) == 0 {
		return Manifest{}, errors.New("invalid update manifest")
	}
	return m, nil
}
