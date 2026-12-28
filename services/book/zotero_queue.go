package book

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type queuedEdit struct {
	Change            ZoteroChange
	Batch, File, Hash string
}
type editQueue struct {
	Root, Server, Problem string
	Uncertain             bool
	Entries               []queuedEdit
	dir                   string
}

func openQueue(id, root string) (*editQueue, error) {
	home, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(home, "hreader", "data", "zotero-queue", fmt.Sprintf("%x", sha256.Sum256([]byte(id+"\x00"+root))))
	q := &editQueue{Root: root, dir: dir}
	b, err := os.ReadFile(filepath.Join(dir, "pending.json"))
	if os.IsNotExist(err) {
		return q, nil
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(b, q); err != nil {
		return nil, err
	}
	if q.Root != root {
		return nil, errZoteroChanged
	}
	return q, nil
}
func (q *editQueue) save() error {
	if err := os.MkdirAll(q.dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(q.dir, ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(q)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), filepath.Join(q.dir, "pending.json"))
}
func (q *editQueue) path(r queuedEdit) string {
	key := r.Change.Key
	if r.Change.Action == "restore" {
		key = "tmp-" + r.Batch
	}
	return filepath.Join(q.dir, filepath.Base(key), filepath.Base(r.File))
}
func digestPDF(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	_, err = io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), err
}
func tempKey() string { return "tmp-" + uuid.NewString() }
func localID(key string) int64 {
	h := sha256.Sum256([]byte(key))
	var n int64 = 1
	for _, b := range h[:6] {
		n = n*256 + int64(b)
	}
	return n
}
func stagePDFs(id, root, target string, files []string) (ImportResult, error) {
	var out ImportResult
	q, err := openQueue(id, root)
	if err != nil {
		return out, err
	}
	lib, err := readZoteroSQLite(root)
	if err != nil {
		return out, err
	}
	q.overlay(&lib)
	if target != "" && lib.folder(target) == nil {
		return out, errZoteroChanged
	}
	if len(q.Entries) == 0 {
		q.Server = zoteroIdentity(root)
	}
	batch := uuid.NewString()
	for _, src := range files {
		info, err := importSource(src)
		if err != nil || info.Size() > 4<<30 || !zoteroPathSegment(filepath.Base(src)) {
			out.Skipped++
			continue
		}
		r := queuedEdit{Batch: batch, File: filepath.Base(src), Change: ZoteroChange{Action: "import", Key: tempKey(), Target: target}}
		path := q.path(r)
		if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return ImportResult{}, err
		}
		if err = copyPDF(src, path, info); err != nil {
			out.Skipped++
			out.Problem = err.Error()
			continue
		}
		r.Hash, err = digestPDF(path)
		if err != nil {
			return ImportResult{}, err
		}
		q.Entries = append(q.Entries, r)
		out.Done++
	}
	if out.Done > 0 {
		out.Undo = batch
		err = q.save()
	}
	return out, err
}
func (l *ZoteroLibrary) folder(k string) *ZoteroCollection {
	for i := range l.Collections {
		if l.Collections[i].Key == k {
			return &l.Collections[i]
		}
	}
	return nil
}
func (q *editQueue) project(l *ZoteroLibrary, r queuedEdit) error {
	c := r.Change
	dst := l.folder(c.Target)
	var to int64
	if dst != nil {
		to = dst.ID
	}
	if c.Target != "" && dst == nil && c.Action != "reassign" {
		return errZoteroChanged
	}
	switch c.Action {
	case "restore":
		for i, p := range l.MissingPDFs {
			if p.Key != c.Key || p.Owner != c.Source || p.AttachmentVersion != c.Version || p.Filename != r.File {
				continue
			}
			// The initial check runs before staging. Subsequent shelf reads
			// expose the queued copy, including when the peer disconnects.
			if r.Hash != "" {
				path := q.path(r)
				info, err := importSource(path)
				if err != nil {
					return err
				}
				p.Book.ID, p.Book.Path, p.Book.Version = path, path, fileVersion(info)
				l.PDFs = append(l.PDFs, p)
				l.MissingPDFs = slices.Delete(l.MissingPDFs, i, i+1)
			}
			return nil
		}
		return errZoteroChanged
	case "import":
		path := q.path(r)
		info, err := importSource(path)
		if err != nil {
			return err
		}
		ids := []int64{}
		if to != 0 {
			ids = append(ids, to)
		}
		title := strings.TrimSuffix(r.File, filepath.Ext(r.File))
		l.PDFs = append(l.PDFs, ZoteroPDF{Book: BookInfo{ID: path, Path: path, Title: title, Version: fileVersion(info)}, Owner: c.Key, Key: c.Key, Filename: r.File, AttachmentTitle: title, CollectionIDs: ids})
		return nil
	case "create":
		l.Collections = append(l.Collections, ZoteroCollection{Key: c.Key, Name: c.Name, ID: localID(c.Key), ParentID: to})
		return nil
	case "rename", "nest", "trashCollection":
		f := l.folder(c.Key)
		if f == nil || f.Version != c.Version {
			return errZoteroChanged
		}
		switch c.Action {
		case "rename":
			f.Name = c.Name
		case "nest":
			parents := map[int64]int64{}
			for _, x := range l.Collections {
				parents[x.ID] = x.ParentID
			}
			for i, k := 0, to; k != 0; i, k = i+1, parents[k] {
				if k == f.ID || i > len(parents) {
					return errors.New("不能移到自身或子分类")
				}
			}
			f.ParentID = to
		case "trashCollection":
			removed := map[int64]bool{f.ID: true}
			for more := true; more; {
				more = false
				for _, x := range l.Collections {
					if removed[x.ParentID] && !removed[x.ID] {
						removed[x.ID] = true
						more = true
					}
				}
			}
			l.Collections = slices.DeleteFunc(l.Collections, func(x ZoteroCollection) bool { return removed[x.ID] })
			for i := range l.PDFs {
				l.PDFs[i].CollectionIDs = slices.DeleteFunc(l.PDFs[i].CollectionIDs, func(n int64) bool { return removed[n] })
			}
		}
		return nil
	}
	found := false
	for i := range l.PDFs {
		p := &l.PDFs[i]
		attachment := c.Action == "attachmentTitle" || c.Action == "trashAttachment" || c.Action == "reassign"
		key, v := p.Owner, p.OwnerVersion
		if attachment {
			key, v = p.Key, p.AttachmentVersion
		}
		if key != c.Key {
			continue
		}
		if v != c.Version {
			return errZoteroChanged
		}
		found = true
		switch c.Action {
		case "title":
			p.Book.Title = c.Name
		case "attachmentTitle":
			p.AttachmentTitle = c.Name
			if p.Owner == p.Key {
				p.Book.Title = c.Name
			}
		case "move", "remove", "add":
			if c.Action != "add" {
				f := l.folder(c.Source)
				if f == nil || !slices.Contains(p.CollectionIDs, f.ID) {
					return errZoteroChanged
				}
				p.CollectionIDs = slices.DeleteFunc(p.CollectionIDs, func(n int64) bool { return n == f.ID })
			}
			if c.Action != "remove" {
				if to == 0 {
					return errZoteroChanged
				}
				if !slices.Contains(p.CollectionIDs, to) {
					p.CollectionIDs = append(p.CollectionIDs, to)
				}
			}
		case "reassign":
			for _, t := range l.Targets {
				if t.Key == c.Target && t.Version == c.TargetVersion && p.Owner != t.Key {
					ids := []int64{}
					for _, x := range l.PDFs {
						if x.Owner == t.Key {
							ids = slices.Clone(x.CollectionIDs)
							break
						}
					}
					if p.Owner == p.Key {
						for _, id := range p.CollectionIDs {
							if !slices.Contains(ids, id) {
								ids = append(ids, id)
							}
						}
					}
					p.Owner = t.Key
					p.OwnerVersion = t.Version
					p.Book.Title = t.Title
					p.Author = t.Author
					for j := range l.PDFs {
						if l.PDFs[j].Owner == t.Key {
							l.PDFs[j].CollectionIDs = slices.Clone(ids)
						}
					}
					return nil
				}
			}
			return errZoteroChanged
		case "trashItem", "trashAttachment":
		default:
			return errZoteroChanged
		}
	}
	if !found {
		return errZoteroChanged
	}
	if c.Action == "trashItem" || c.Action == "trashAttachment" {
		l.PDFs = slices.DeleteFunc(l.PDFs, func(p ZoteroPDF) bool {
			return c.Action == "trashItem" && p.Owner == c.Key || c.Action == "trashAttachment" && p.Key == c.Key
		})
		if c.Action == "trashItem" {
			l.Targets = slices.DeleteFunc(l.Targets, func(t ZoteroTarget) bool { return t.Key == c.Key })
		}
	}
	if c.Action == "title" {
		for i := range l.Targets {
			if l.Targets[i].Key == c.Key {
				l.Targets[i].Title = c.Name
			}
		}
	}
	return nil
}

var editLabels = map[string]string{"restore": "补齐 PDF", "create": "新建分类", "rename": "重命名分类", "nest": "移动分类", "import": "导入 PDF", "trashCollection": "分类移至回收站", "trashItem": "文献移至回收站", "trashAttachment": "附件移至回收站", "add": "添加到分类", "move": "移动文献", "remove": "移出分类", "title": "修改文献标题", "attachmentTitle": "修改附件标题", "reassign": "更改附件归属"}

// Only remove a prefix independently confirmed by the current Zotero instance.
// Native sync may already have downloaded exactly the requested PDF.
func (q *editQueue) reconcileCompleted(l *ZoteroLibrary) error {
	if l.Server == "" || (q.Server != "" && l.Server != q.Server) {
		return nil
	}
	n := 0
	for _, entry := range q.Entries {
		c := entry.Change
		if !zKey.MatchString(c.Key) {
			break
		}
		if c.Action == "restore" && entry.Hash != "" {
			found := slices.IndexFunc(l.PDFs, func(p ZoteroPDF) bool { return p.Key == c.Key && p.Owner == c.Source })
			if found < 0 {
				break
			}
			if h, err := digestPDF(l.PDFs[found].Book.Path); err != nil || h != entry.Hash {
				break
			}
		} else if c.Action != "trashCollection" || l.folder(c.Key) != nil {
			break
		}
		n++
	}
	if n == 0 {
		return nil
	}
	done := q.Entries[:n]
	q.Entries = q.Entries[n:]
	q.Problem = ""
	q.Uncertain = false
	if err := q.save(); err != nil {
		return err
	}
	for _, r := range done {
		if r.Change.Action == "restore" {
			q.cleanup(r)
		}
	}
	return nil
}

func (q *editQueue) overlay(l *ZoteroLibrary) {
	l.SyncError = q.Problem
	if q.Uncertain && q.Problem == "" {
		l.SyncError = "上次写入结果未知，请先核对 Zotero，避免重复导入"
	}
	for _, r := range q.Entries {
		c := r.Change
		name := r.File
		if name == "" {
			name = c.Name
		}
		if name == "" {
			name = c.Key
		}
		l.Pending = append(l.Pending, editLabels[c.Action]+" · "+name)
		if err := q.project(l, r); err != nil && l.SyncError == "" {
			l.SyncError = err.Error()
		}
	}
}
func (a *BookService) ReadZoteroLibrary(dir string) (ZoteroLibrary, error) {
	a.editor.Lock()
	defer a.editor.Unlock()
	a.chatZotero = nil
	l, err := readBaseZotero(dir)
	if err != nil || l.LocalAPISetup != "" {
		return l, err
	}
	settings, err := a.librarySettings()
	if err != nil {
		return l, nil
	}
	for _, entry := range settings.Libraries {
		if entry.ID == settings.LastLibraryID && entry.Kind == zoteroSource && entry.Path == dir {
			q, err := openQueue(entry.ID, dir)
			if err != nil {
				return l, err
			}
			if err = q.reconcileCompleted(&l); err != nil {
				return l, err
			}
			q.overlay(&l)
			break
		}
	}
	a.chatZoteroRoot, a.chatZotero = dir, &l
	return l, nil
}
func (e *zoteroEditor) offlineChange(id, root string, changes []ZoteroChange, undo string) (ZoteroResult, error) {
	q, err := openQueue(id, root)
	var res ZoteroResult
	if err != nil {
		return res, err
	}
	n := len(q.Entries)
	if undo == "sync" {
		if n == 0 {
			return res, nil
		}
		return e.flushQueue(q)
	}
	if undo != "" {
		if n == 0 {
			return res, errZoteroChanged
		}
		batch := q.Entries[n-1].Batch
		if undo != "last" && undo != batch {
			return res, errZoteroChanged
		}
		for n > 0 && q.Entries[n-1].Batch == batch {
			n--
		}
		tail := q.Entries[n:]
		q.Entries = q.Entries[:n]
		uncertain := q.Uncertain
		if n == 0 {
			q.Uncertain = false
			q.Problem = ""
		}
		if err = q.save(); err != nil {
			return res, err
		}
		for _, r := range tail {
			if r.File != "" && !uncertain {
				q.cleanup(r)
			}
		}
		res.Done = len(tail)
		return res, nil
	}
	l, err := readZoteroSQLite(root)
	if err != nil {
		return res, err
	}
	q.overlay(&l)
	if l.SyncError != "" {
		return res, errors.New(l.SyncError)
	}
	if n == 0 {
		q.Server = zoteroIdentity(root)
	}
	batch := uuid.NewString()
	for _, c := range changes {
		c.Name = strings.TrimSpace(c.Name)
		if c.Action == "create" {
			c.Key = tempKey()
		}
		if c.Action == "restore" || c.Action == "import" || editLabels[c.Action] == "" {
			return res, errZoteroChanged
		}
		switch c.Action {
		case "create", "rename", "title", "attachmentTitle":
			if c.Name == "" {
				return res, errors.New("名称不能为空")
			}
		}
		r := queuedEdit{Batch: batch, Change: c}
		if err = q.project(&l, r); err != nil {
			return res, err
		}
		q.Entries = append(q.Entries, r)
	}
	res.Done = len(changes)
	res.Undo = batch
	return res, q.save()
}
func (q *editQueue) cleanup(r queuedEdit) {
	if (r.Change.Action != "restore" && !strings.HasPrefix(r.Change.Key, "tmp-")) || !zoteroPathSegment(r.File) {
		return
	}
	path := q.path(r)
	if h, err := digestPDF(path); err == nil && h == r.Hash {
		os.Remove(path)
		os.Remove(filepath.Dir(path))
	}
}
func (e *zoteroEditor) flushQueue(q *editQueue) (ZoteroResult, error) {
	var res ZoteroResult
	api := newZoteroLocalAPI()
	api.server = zoteroIdentity(q.Root)
	if api.server == "" || q.Server != "" && q.Server != api.server {
		return res, errZoteroChanged
	}
	if q.Uncertain {
		return res, errUncertain
	}
	if e.server != api.server {
		e.server = api.server
		e.token = ""
		e.ticket = ""
		e.undo = nil
	}
	if err := e.authorize(api); err != nil {
		return res, err
	}
	q.Server = api.server
	for len(q.Entries) > 0 {
		if err := e.sendHead(api, q); err != nil {
			q.Problem = err.Error()
			if q.Uncertain {
				q.Problem += "。请核对 Zotero，未自动重试"
			}
			if saveErr := q.save(); saveErr != nil {
				return res, saveErr
			}
			res.Problem = q.Problem
			return res, nil
		}
		res.Done++
	}
	return res, nil
}

// Persist intent before sending; an interrupted write cannot be blindly replayed.
func (e *zoteroEditor) sendHead(api zoteroLocalAPI, q *editQueue) error {
	r := q.Entries[0]
	c := r.Change
	var plan zPatch
	var info os.FileInfo
	var err error
	if c.Action == "import" || c.Action == "restore" {
		info, err = importSource(q.path(r))
		if err != nil {
			return err
		}
		if h, err := digestPDF(q.path(r)); err != nil || h != r.Hash {
			return errors.New("待导入 PDF 已变化")
		}
		if c.Target != "" {
			if _, err = api.object("collections", c.Target); err != nil {
				return err
			}
		}
	} else {
		plan, err = api.plan(c)
		if err != nil {
			return err
		}
	}
	if err = e.authorize(api); err != nil {
		return err
	}
	q.Uncertain = true
	q.Problem = ""
	if err = q.save(); err != nil {
		return err
	}
	key := c.Key
	var version int64
	switch c.Action {
	case "restore":
		if err = e.restorePDF(api, q.Root, c, q.path(r), r.File); err != nil {
			return err
		}
		version = c.Version
	case "import":
		item, err := e.importAttachment(api, q.Root, c.Target, q.path(r), info)
		if err != nil {
			return err
		}
		if h, err := digestPDF(item.path); err != nil || h != r.Hash {
			return errUncertain
		}
		key, version = item.key, item.version
	case "create":
		var reply attachmentCreateReply
		if err = e.send(api, "/collections", []any{plan.value}, &reply); err != nil {
			return err
		}
		key, err = reply.createdKey()
		if err != nil {
			return errUncertain
		}
		obj, err := api.object("collections", key)
		if err != nil || obj.Data.Name != c.Name {
			return errUncertain
		}
		version = *obj.Version
	default:
		if err = e.execute(api, plan); err != nil {
			return err
		}
		version = e.lastVersion
	}
	for i := 1; i < len(q.Entries); i++ {
		x := &q.Entries[i].Change
		if x.Key == c.Key && x.Version == c.Version {
			x.Key = key
			x.Version = version
		}
		if x.Target == c.Key {
			x.Target = key
			if x.Action == "reassign" && x.TargetVersion == c.Version {
				x.TargetVersion = version
			}
		}
		if x.Source == c.Key {
			x.Source = key
		}
	}
	q.Entries = q.Entries[1:]
	q.Uncertain = false
	if err = q.save(); err != nil {
		return err
	}
	if r.File != "" {
		q.cleanup(r)
	}
	return nil
}
