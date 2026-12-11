package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"regexp"
	"strings"
	"time"
)

var checksumName = regexp.MustCompile(`^SHA256SUMS(?:-[A-Za-z0-9_.-]+)?\.txt$`)

func (s *Service) downloadOption(source releaseSource, release release) downloadOption {
	var manifests []string
	for _, file := range release.Assets {
		if checksumName.MatchString(file.Name) {
			manifests = append(manifests, file.Name)
		}
	}
	return downloadOption{
		source:    source,
		tag:       release.Tag,
		asset:     s.target.selectAsset(release, len(manifests) > 0),
		manifests: manifests,
	}
}

func digestValue(digest string) (string, bool) {
	value, ok := strings.CutPrefix(digest, "sha256:")
	bytes, err := hex.DecodeString(value)
	return "sha256:" + strings.ToLower(value), ok && err == nil && len(bytes) == sha256.Size
}

func (s *Service) resolveDigest(ctx context.Context, option downloadOption) (string, error) {
	if digest, valid := digestValue(option.asset.Digest); valid {
		return digest, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	for _, manifest := range option.manifests {
		resp, err := s.get(ctx, option.source.assetURL(option.tag, manifest))
		if err != nil {
			continue
		}
		const maxManifest = 64 << 10
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxManifest+1))
		resp.Body.Close()
		if err != nil || len(data) > maxManifest {
			continue
		}
		for _, line := range strings.Split(string(data), "\n") {
			fields := strings.Fields(line)
			if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == option.asset.Name {
				if digest, valid := digestValue("sha256:" + fields[0]); valid {
					return digest, nil
				}
			}
		}
	}
	return "", errors.New("找不到安装包对应的 SHA-256 校验值")
}
