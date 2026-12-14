package backup

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

func publishAsset(src, dir, hash string) (int64, error) {
	if !assetName.MatchString("assets/" + hash) {
		return 0, fmt.Errorf("附件 ID 无效")
	}
	folder := filepath.Join(dir, "assets", hash[:2])
	if err := os.MkdirAll(folder, 0700); err != nil {
		return 0, err
	}
	target := filepath.Join(folder, hash)
	if f, err := os.Open(target); err == nil {
		h := sha256.New()
		n, err := io.Copy(h, f)
		f.Close()
		if err == nil && fmt.Sprintf("%x", h.Sum(nil)) == hash {
			return n, nil
		}
	}
	in, err := os.Open(filepath.Join(src, hash))
	if err != nil {
		return 0, err
	}
	defer in.Close()
	out, err := os.CreateTemp(folder, ".import-*")
	if err != nil {
		return 0, err
	}
	defer os.Remove(out.Name())
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(sum, out), in)
	if err == nil {
		err = out.Sync()
	}
	if e := out.Close(); err == nil {
		err = e
	}
	if err != nil {
		return 0, err
	}
	if fmt.Sprintf("%x", sum.Sum(nil)) != hash {
		return 0, fmt.Errorf("附件内容发生变化")
	}
	return n, os.Rename(out.Name(), target)
}
