package remotelibrary

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"hreader/services/book"
	"hreader/services/storage"
)

type Metadata struct {
	Digest     string
	Size       int64
	Key, Owner string
}
type Caller interface {
	Call(context.Context, string, any, any) error
}
type Client struct{ locks [32]sync.Mutex }

func digest(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

// A partial file is only reusable for the same expected digest. Verify the
// complete result before publishing it, even when resumed on another link.
func (c *Client) Fetch(ctx context.Context, ch Caller, r Request, progress func(int64, int64)) (string, error) {
	var m Metadata
	if err := ch.Call(ctx, "library.info", r, &m); err != nil {
		return "", err
	}
	if r.Key != "" && (r.Key != m.Key || r.Owner != m.Owner) {
		return "", stale
	}
	raw, err := hex.DecodeString(m.Digest)
	if err != nil || len(raw) != sha256.Size || m.Size < 5 || m.Size > 16<<30 {
		return "", errors.New("无效的远程 PDF 信息或超过 16 GB")
	}
	lock := &c.locks[int(raw[0])%len(c.locks)]
	lock.Lock()
	defer lock.Unlock()
	dir, err := storage.Path("cache", "remote")
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, m.Digest+".pdf")
	if digest(path) == m.Digest {
		return path, nil
	}
	tmp := path + ".part"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return "", err
	}
	defer f.Close()
	r.Offset, err = f.Seek(0, io.SeekEnd)
	if err != nil {
		return "", err
	}
	for r.Offset < m.Size {
		var buf []byte
		if err = ch.Call(ctx, "library.block", r, &buf); err != nil {
			return "", err
		}
		if int64(len(buf)) != min(int64(block), m.Size-r.Offset) {
			return "", stale
		}
		if _, err = f.Write(buf); err != nil {
			return "", err
		}
		r.Offset += int64(len(buf))
		if progress != nil {
			progress(r.Offset, m.Size)
		}
	}
	var header [1024]byte
	n, _ := f.ReadAt(header[:], 0)
	if err = f.Close(); err != nil {
		return "", err
	}
	if r.Offset != m.Size || !bytes.Contains(header[:n], []byte("%PDF-")) || digest(tmp) != m.Digest {
		os.Remove(tmp)
		return "", errors.New("PDF 校验失败，请重新下载")
	}
	if err = os.Rename(tmp, path); err != nil {
		return "", err
	}
	return path, nil
}

func safeName(name string) bool {
	return name != "" && name != "." && name != ".." && filepath.IsLocal(name) && !strings.ContainsAny(name, "/\\:\x00") && strings.TrimRight(name, ". ") == name
}

// Save only beneath the user-selected folder. Avoid merging through a link
// into another library. Never truncate a user's existing file.
func Save(src, dir, relative string) (string, error) {
	base, err := book.DownloadFolder(dir)
	if err != nil {
		return "", err
	}
	parts := strings.Split(relative, "/")
	for _, p := range parts {
		if !safeName(p) {
			return "", errors.New("远程文件名无效")
		}
	}
	name := parts[len(parts)-1]
	if !strings.EqualFold(filepath.Ext(name), ".pdf") {
		return "", stale
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return "", err
	}
	defer root.Close()
	sub := "."
	for _, p := range parts[:len(parts)-1] {
		sub = filepath.Join(sub, p)
		if err = root.Mkdir(sub, 0755); err != nil && !os.IsExist(err) {
			return "", err
		}
		if info, err := root.Lstat(sub); err != nil || !info.IsDir() {
			return "", errors.New("下载目录包含链接或不可用")
		}
		if _, err = root.Lstat(filepath.Join(sub, "zotero.sqlite")); !os.IsNotExist(err) {
			return "", errors.New("请勿下载到 Zotero 数据目录")
		}
	}
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	tempName := filepath.Join(sub, ".hreader-"+uuid.NewString()+".part")
	tmp, err := root.OpenFile(tempName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	defer root.Remove(tempName)
	_, err = io.Copy(tmp, in)
	closeErr := tmp.Close()
	if err != nil {
		return "", err
	}
	if closeErr != nil {
		return "", closeErr
	}
	for i := 1; i <= 10000; i++ {
		dest := filepath.Join(sub, name)
		if i > 1 {
			dest = filepath.Join(sub, fmt.Sprintf("%s (%d).pdf", strings.TrimSuffix(name, filepath.Ext(name)), i))
		}
		path := filepath.Join(base, dest)
		err = root.Link(tempName, dest)
		if err == nil {
			return path, nil
		}
		if !os.IsExist(err) {
			return "", err
		}
		if info, err := root.Lstat(dest); err == nil && info.Mode().IsRegular() && digest(path) == strings.TrimSuffix(filepath.Base(src), ".pdf") {
			return path, nil
		}
	}
	return "", errors.New("同名文件过多")
}

// Cache only contains verified files and resumable blocks. Saved copies
// and staged Zotero attachments live outside this directory.
func (c *Client) Cache(clear bool, keep string) (int64, error) {
	dir, err := storage.Path("cache", "remote")
	if err != nil {
		return 0, err
	}
	list, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var total int64
	for _, entry := range list {
		if !entry.Type().IsRegular() {
			continue
		}
		name := entry.Name()
		suffix := strings.TrimSuffix(name, ".part")
		if !strings.HasSuffix(suffix, ".pdf") {
			continue
		}
		raw, err := hex.DecodeString(strings.TrimSuffix(suffix, ".pdf"))
		if err != nil || len(raw) != sha256.Size {
			continue
		}
		path := filepath.Join(dir, name)
		lock := &c.locks[int(raw[0])%len(c.locks)]
		if clear && keep != path && lock.TryLock() {
			err = os.Remove(path)
			lock.Unlock()
			if err != nil && !os.IsNotExist(err) {
				return 0, err
			}
			continue
		}
		if info, err := entry.Info(); err == nil {
			total += info.Size()
		}
	}
	return total, nil
}
