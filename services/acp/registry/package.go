package registry

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type packageManifest struct {
	Name    string      `json:"name"`
	Version string      `json:"version"`
	Main    string      `json:"main"`
	Bin     packageBins `json:"bin"`
}

type packageBins map[string]string

func (b *packageBins) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		*b = nil
		return nil
	}
	var single string
	if err := json.Unmarshal(data, &single); err == nil {
		*b = packageBins{"": single}
		return nil
	}
	var multiple map[string]string
	if err := json.Unmarshal(data, &multiple); err != nil {
		return err
	}
	*b = multiple
	return nil
}

func readPackageManifest(packageDir string) (packageManifest, error) {
	data, err := os.ReadFile(filepath.Join(packageDir, "package.json"))
	if err != nil {
		return packageManifest{}, err
	}
	var manifest packageManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return packageManifest{}, err
	}
	return manifest, nil
}

// manifestEntryPath applies npm's bin resolution order: a single bin, the bin
// named after the package, the first sorted bin, then main.
func manifestEntryPath(packageDir string, manifest packageManifest) string {
	candidate := ""
	if len(manifest.Bin) == 1 {
		for _, value := range manifest.Bin {
			candidate = value
		}
	}
	if candidate == "" {
		preferred := filepath.Base(packageDir)
		if value, ok := manifest.Bin[preferred]; ok {
			candidate = value
		}
	}
	if candidate == "" && len(manifest.Bin) > 0 {
		keys := make([]string, 0, len(manifest.Bin))
		for key := range manifest.Bin {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		candidate = manifest.Bin[keys[0]]
	}
	if candidate == "" {
		candidate = manifest.Main
	}
	if candidate == "" {
		return ""
	}
	if filepath.IsAbs(candidate) {
		return candidate
	}
	return filepath.Join(packageDir, filepath.FromSlash(strings.ReplaceAll(candidate, "\\", "/")))
}
