package book

import (
	"crypto/md5"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
)

// RestoreMissing never creates an item. Require the current local attachment,
// its owner, and the version seen in the preview, even for a deferred write.
func RestoreMissing(b *BookService, id string, c ZoteroChange, src, filename string) error {
	b.editor.Lock()
	defer b.editor.Unlock()
	settings, err := b.librarySettings()
	if err != nil {
		return err
	}
	for _, entry := range settings.Libraries {
		if entry.Kind != "zotero" || entry.ID != id || settings.LastLibraryID != id {
			continue
		}
		root := entry.Path
		server := zoteroIdentity(root)
		if server == "" || !zKey.MatchString(c.Key) || !zoteroPathSegment(filename) || !strings.EqualFold(filepath.Ext(filename), ".pdf") {
			return errZoteroChanged
		}
		q, err := openQueue(id, root)
		if err != nil {
			return err
		}
		if q.Uncertain || q.Problem != "" || q.Server != "" && q.Server != server {
			return errZoteroChanged
		}
		for _, r := range q.Entries {
			if r.Change.Key == c.Key || r.Change.Key == c.Source {
				return errors.New("请先处理此文献的待同步修改")
			}
		}
		c.Action = "restore"
		r := queuedEdit{Batch: uuid.NewString(), Change: c, File: filename}
		info, err := importSource(src)
		if err != nil || info.Size() >= 4<<30 {
			return errors.New("无法补齐此 PDF")
		}
		api := newZoteroLocalAPI()
		api.server = server
		if _, err := api.object("items", c.Key); err == nil {
			if b.editor.server != server {
				b.editor.server = server
				b.editor.token = ""
				b.editor.ticket = ""
				b.editor.undo = nil
			}
			return b.editor.restorePDF(api, root, c, src, filename)
		}
		l, err := readZoteroSQLite(root)
		if err != nil {
			return errors.New("请检查本机 Zotero 连接与授权")
		}
		if err = q.project(&l, r); err != nil {
			return err
		}
		if err = os.MkdirAll(filepath.Dir(q.path(r)), 0700); err != nil {
			return err
		}
		if err = copyPDF(src, q.path(r), info); err != nil {
			return err
		}
		r.Hash, err = digestPDF(q.path(r))
		if err != nil {
			return err
		}
		q.Server = server
		q.Entries = append(q.Entries, r)
		return q.save()
	}
	return errZoteroChanged
}

func (e *zoteroEditor) restorePDF(api zoteroLocalAPI, root string, c ZoteroChange, src, name string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	h := md5.New()
	if _, err = io.Copy(h, f); err != nil {
		return err
	}
	sum := fmt.Sprintf("%x", h.Sum(nil))
	obj, err := api.object("items", c.Key)
	if err != nil {
		return err
	}
	d := obj.Data
	owner, _ := d.ParentItem.(string)
	if owner == "" {
		owner = c.Key
	}
	if owner != c.Source || *obj.Version != c.Version || d.ItemType != "attachment" || d.Filename != name || !zoteroPathSegment(name) || (d.LinkMode != "imported_file" && d.LinkMode != "imported_url") {
		return errZoteroChanged
	}
	if d.MD5 != "" && d.MD5 != sum {
		return errors.New("PDF 与本机 Zotero 记录的版本不同，已跳过")
	}
	dest := filepath.Join(root, "storage", c.Key, name)
	if _, err = os.Lstat(dest); !os.IsNotExist(err) {
		return errZoteroChanged
	}
	if err = e.uploadPDF(api, c.Key, f, info, sum, d.MD5, name); err != nil {
		return err
	}
	want, err := digestPDF(src)
	if err != nil {
		return errUncertain
	}
	if got, err := digestPDF(dest); err != nil || got != want {
		return errUncertain
	}
	return nil
}
