package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// githubReleaseAssetSHA256 looks up the SHA-256 digest GitHub stores for a
// release asset. The registry omits checksums for some entries; this is the
// same fallback Zed uses before deciding to install without verification.
func githubReleaseAssetSHA256(ctx context.Context, client *http.Client, apiBase, archiveURL string) (string, bool) {
	owner, repo, tag, asset, ok := githubReleaseParts(archiveURL)
	if !ok {
		return "", false
	}
	if client == nil {
		client = http.DefaultClient
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	requestURL := fmt.Sprintf("%s/repos/%s/%s/releases/tags/%s",
		strings.TrimRight(apiBase, "/"),
		url.PathEscape(owner), url.PathEscape(repo), url.PathEscape(tag))
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return "", false
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("User-Agent", "H-Reader ACP registry")
	response, err := client.Do(request)
	if err != nil {
		return "", false
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", false
	}
	var release struct {
		Assets []struct {
			Name   string `json:"name"`
			Digest string `json:"digest"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&release); err != nil {
		return "", false
	}
	for _, candidate := range release.Assets {
		if candidate.Name != asset {
			continue
		}
		digest, found := strings.CutPrefix(strings.TrimSpace(candidate.Digest), "sha256:")
		if found && len(digest) == 64 {
			return strings.ToLower(digest), true
		}
	}
	return "", false
}

// githubReleaseParts extracts owner, repository, tag and asset path from a
// GitHub release download URL.
func githubReleaseParts(rawURL string) (owner, repo, tag, asset string, ok bool) {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme != "https" || !strings.EqualFold(parsed.Host, "github.com") {
		return "", "", "", "", false
	}
	segments := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	if len(segments) < 6 || segments[2] != "releases" || segments[3] != "download" {
		return "", "", "", "", false
	}
	decode := func(value string) (string, bool) {
		decoded, err := url.PathUnescape(value)
		return decoded, err == nil
	}
	if owner, ok = decode(segments[0]); !ok {
		return "", "", "", "", false
	}
	if repo, ok = decode(segments[1]); !ok {
		return "", "", "", "", false
	}
	if tag, ok = decode(segments[4]); !ok {
		return "", "", "", "", false
	}
	decodedAsset := make([]string, 0, len(segments)-5)
	for _, segment := range segments[5:] {
		value, decoded := decode(segment)
		if !decoded {
			return "", "", "", "", false
		}
		decodedAsset = append(decodedAsset, value)
	}
	return owner, repo, tag, strings.Join(decodedAsset, "/"), true
}
