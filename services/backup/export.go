// Package backup writes portable H-Reader archives without copying the live DB.
package backup

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"hreader/services/database"
)

type Options struct {
	Full        bool     `json:"full"`
	Paths       []string `json:"paths"`
	Providers   bool     `json:"providers"`
	Preferences bool     `json:"preferences"`
}

type Manifest struct {
	Format      int              `json:"format"`
	Schema      int              `json:"schema"`
	Created     time.Time        `json:"created"`
	Device      string           `json:"device"`
	Scope       string           `json:"scope"`
	Counts      map[string]int64 `json:"counts"`
	Providers   bool             `json:"providers"`
	Preferences bool             `json:"preferences"`
}
type checksum struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

type reader struct {
	ctx context.Context
	r   io.Reader
}

func (r reader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(b)
}

type Report func(stage string, done, total int64)

func Export(ctx context.Context, dest string, opt Options, report Report) error {
	if !strings.EqualFold(filepath.Ext(dest), ".hreader") {
		return errors.New("备份文件名应以 .hreader 结尾")
	}
	if opt.Full && len(opt.Paths) > 0 || !opt.Full && len(opt.Paths) == 0 {
		return errors.New("请选择全部数据或指定书籍")
	}
	if report == nil {
		report = func(string, int64, int64) {}
	}
	var hashes []string
	for i, path := range opt.Paths {
		report("正在识别书籍", int64(i), int64(len(opt.Paths)))
		if err := ctx.Err(); err != nil {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		h := sha1.New()
		_, err = io.Copy(h, reader{ctx, f})
		f.Close()
		if err != nil {
			return err
		}
		hashes = append(hashes, hex.EncodeToString(h.Sum(nil)))
	}
	report("正在生成数据快照", 0, 0)
	tmp, err := os.MkdirTemp("", "hreader-export-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	path := filepath.Join(tmp, "snapshot.db")
	if err = os.WriteFile(path, nil, 0600); err != nil {
		return err
	}
	snap, err := database.SnapshotTo(ctx, path, hashes, opt.Providers, opt.Preferences)
	if err != nil {
		return err
	}
	scope := "books"
	if opt.Full {
		scope = "full"
	}
	m := Manifest{
		Format: 1, Schema: 2, Created: time.Now().UTC(), Device: snap.Device,
		Scope: scope, Counts: snap.Counts,
		Providers:   snap.Files["data/providers.json"] != nil,
		Preferences: opt.Full && opt.Preferences && snap.Files["config/preferences.json"] != nil,
	}
	snap.Files["manifest.json"], err = json.Marshal(m)
	if err != nil {
		return err
	}
	out, err := os.CreateTemp(filepath.Dir(dest), ".hreader-*.part")
	if err != nil {
		return err
	}
	defer os.Remove(out.Name())
	defer out.Close()
	z := zip.NewWriter(out)
	z.RegisterCompressor(zip.Deflate, func(w io.Writer) (io.WriteCloser, error) { return flate.NewWriter(w, flate.BestSpeed) })
	sums := map[string]checksum{}
	add := func(name string, r io.Reader, method uint16) error {
		w, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: method})
		if err != nil {
			return err
		}
		h := sha256.New()
		n, err := io.Copy(io.MultiWriter(w, h), reader{ctx, r})
		if err != nil {
			return err
		}
		sums[name] = checksum{hex.EncodeToString(h.Sum(nil)), n}
		return nil
	}
	addFile := func(name, path string, method uint16) error {
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		return add(name, f, method)
	}
	for name, b := range snap.Files {
		if err = add(name, bytes.NewReader(b), zip.Deflate); err != nil {
			return err
		}
	}
	report("正在压缩阅读数据", 0, 0)
	if err = addFile("data/snapshot.db", path, zip.Deflate); err != nil {
		return err
	}
	var done int64
	for hash, size := range snap.Assets {
		report("正在写入附件", done, int64(len(snap.Assets)))
		if _, err = hex.DecodeString(hash); err != nil || len(hash) != 64 {
			return errors.New("附件 ID 无效")
		}
		name := "assets/" + hash
		if err = addFile(name, filepath.Join(snap.Dir, "assets", hash[:2], hash), zip.Store); err != nil {
			return err
		}
		if sums[name].SHA256 != hash || sums[name].Size != size {
			return fmt.Errorf("附件损坏 %s", hash)
		}
		done++
	}
	report("正在完成导出", 0, 0)
	checks, err := json.Marshal(sums)
	if err != nil {
		return err
	}
	if err = add("checksums.json", bytes.NewReader(checks), zip.Deflate); err != nil {
		return err
	}
	if err = z.Close(); err != nil {
		return err
	}
	if err = out.Sync(); err != nil {
		return err
	}
	if err = out.Close(); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return os.Rename(out.Name(), dest)
}
