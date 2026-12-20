package book

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

type ImportResult struct {
	Done    int    `json:"done"`
	Skipped int    `json:"skipped"`
	Problem string `json:"problem"`
	Undo    string `json:"undo"`
}

type importedPDF struct {
	path    string
	info    os.FileInfo
	key     string
	version int64
}

type importHistory struct {
	sync.Mutex
	id, server, ticket string
	expires            time.Time
	copies             []importedPDF
}

func importSource(path string) (os.FileInfo, error) {
	if !filepath.IsAbs(path) || !strings.EqualFold(filepath.Ext(path), ".pdf") {
		return nil, errors.New("请选择 PDF 文件")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("无法读取文件或文件为链接")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var header [1024]byte
	n, _ := f.Read(header[:])
	if !bytes.Contains(header[:n], []byte("%PDF-")) {
		return nil, errors.New("文件缺少 PDF 标识")
	}
	return info, nil
}

func importCopy(dir, src string, info os.FileInfo) (importedPDF, error) {
	fileChanges.Lock()
	defer fileChanges.Unlock()
	if actual, err := safeFolder(dir); err != nil || actual != dir {
		return importedPDF{}, errors.New("目标目录已变化或受保护")
	}
	name := filepath.Base(src)
	ext := filepath.Ext(name)
	for i := 1; ; i++ {
		dest := filepath.Join(dir, name)
		if i == 1 {
			if existing, err := os.Stat(dest); err == nil && os.SameFile(info, existing) {
				return importedPDF{}, nil
			}
		}
		err := copyPDF(src, dest, info)
		if os.IsExist(err) {
			name = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(filepath.Base(src), ext), i+1, ext)
			continue
		}
		if err != nil {
			return importedPDF{}, err
		}
		saved, err := os.Lstat(dest)
		return importedPDF{path: dest, info: saved}, err
	}
}

func (a *BookService) ImportPDFs(id, server, target string, files []string) (ImportResult, error) {
	h := &a.imports
	h.Lock()
	defer h.Unlock()
	var r ImportResult
	settings, err := a.librarySettings()
	if err != nil {
		return r, err
	}
	if id == "" || id != settings.LastLibraryID {
		return r, errors.New("当前书库已切换")
	}
	if server == "offline" {
		for _, entry := range settings.Libraries {
			if entry.ID == id && entry.Kind == zoteroSource {
				a.editor.Lock()
				defer a.editor.Unlock()
				return stagePDFs(id, entry.Path, target, files)
			}
		}
		return r, errZoteroChanged
	}
	var save func(string, os.FileInfo) (importedPDF, error)
	if server == "" {
		root, err := a.folderRoot(id)
		if err != nil {
			return r, err
		}
		dir, err := localDirectory(root, target)
		if err != nil {
			return r, err
		}
		save = func(src string, info os.FileInfo) (importedPDF, error) { return importCopy(dir, src, info) }
	} else {
		var root string
		for _, entry := range settings.Libraries {
			if entry.ID == id && entry.Kind == zoteroSource && zoteroIdentity(entry.Path) == server {
				root = entry.Path
			}
		}
		if root == "" {
			return r, errZoteroChanged
		}
		e := &a.editor
		e.Lock()
		defer e.Unlock()
		api := newZoteroLocalAPI()
		api.server = server
		if e.server != server {
			e.server = server
			e.token = ""
			e.ticket = ""
			e.undo = nil
		}
		if target != "" {
			if _, err := api.object("collections", target); err != nil {
				return r, err
			}
		}
		save = func(src string, info os.FileInfo) (importedPDF, error) {
			return e.importAttachment(api, root, target, src, info)
		}
	}
	var copies []importedPDF
	for _, src := range files {
		if !strings.EqualFold(filepath.Ext(src), ".pdf") {
			r.Skipped++
			continue
		}
		info, err := importSource(src)
		if err != nil {
			r.Skipped++
			r.Problem = err.Error()
			continue
		}
		item, err := save(src, info)
		if err != nil {
			r.Problem = err.Error()
			if server != "" {
				r.Skipped = len(files) - len(copies)
				break
			}
			r.Skipped++
			continue
		}
		if item.info == nil {
			r.Skipped++
			continue
		}
		copies = append(copies, item)
	}
	r.Done = len(copies)
	if r.Done > 0 {
		h.id, h.server, h.ticket, h.copies, h.expires = id, server, uuid.NewString(), copies, time.Now().Add(time.Minute)
		r.Undo = h.ticket
	}
	return r, nil
}

func (a *BookService) UndoImport(id, ticket string) (int, error) {
	h := &a.imports
	h.Lock()
	defer h.Unlock()
	settings, err := a.librarySettings()
	if err != nil || settings.LastLibraryID != id || h.id != id || ticket == "" || ticket != h.ticket || time.Now().After(h.expires) {
		return 0, errors.New("撤销已失效")
	}
	h.ticket = ""
	done := 0
	for _, item := range h.copies {
		now, err := os.Lstat(item.path)
		if err != nil || !os.SameFile(now, item.info) || fileVersion(now) != fileVersion(item.info) {
			continue
		}
		if h.server == "" {
			if a.ChangePDF(id, item.path, fileVersion(now), "trash", "") == nil {
				done++
			}
			continue
		}
		result, err := a.ChangeZotero(id, h.server, []ZoteroChange{{Action: "trashAttachment", Key: item.key, Version: item.version}}, "")
		if err != nil || result.Done != 1 {
			break
		}
		done++
	}
	h.copies = nil
	return done, nil
}
