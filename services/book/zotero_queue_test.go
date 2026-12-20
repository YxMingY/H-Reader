package book

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestOfflineQueueRestartUndo(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("APPDATA", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	root := syntheticQueueRoot(t)
	var e zoteroEditor
	edit := func(changes ...ZoteroChange) ZoteroResult {
		t.Helper()
		res, err := e.offlineChange("test", root, changes, "")
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	load := func() (*editQueue, ZoteroLibrary) {
		t.Helper()
		q, err := openQueue("test", root)
		if err != nil {
			t.Fatal(err)
		}
		l, err := readZoteroSQLite(root)
		if err != nil {
			t.Fatal(err)
		}
		q.overlay(&l)
		if l.SyncError != "" {
			t.Fatal(l.SyncError)
		}
		return q, l
	}
	edit(ZoteroChange{Action: "create", Name: "离线分类", Target: "ABCD2345"})
	q, _ := load()
	parent := q.Entries[0].Change.Key
	src := filepath.Join(home, "测试.pdf")
	if err := os.WriteFile(src, []byte("%PDF-1.7 test"), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := stagePDFs("test", root, parent, []string{src})
	if err != nil || r.Done != 1 {
		t.Fatal(r, err)
	}
	if err = os.Remove(src); err != nil {
		t.Fatal(err)
	}
	q, l := load()
	pdf := l.PDFs[len(l.PDFs)-1]
	if pdf.CollectionIDs[0] != l.folder(parent).ID || len(l.Pending) != 2 {
		t.Fatal(l)
	}
	batch := edit(ZoteroChange{Action: "attachmentTitle", Key: pdf.Key, Name: "新标题"}, ZoteroChange{Action: "move", Key: pdf.Key, Source: parent, Target: "ABCD2345"})
	_, l = load()
	if l.PDFs[len(l.PDFs)-1].Book.Title != "新标题" {
		t.Fatal(l)
	}
	if _, err = e.offlineChange("test", root, nil, r.Undo); err == nil {
		t.Fatal("undid dependency")
	}
	for _, ticket := range []string{batch.Undo, r.Undo} {
		if _, err = e.offlineChange("test", root, nil, ticket); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = os.Stat(pdf.Book.Path); !os.IsNotExist(err) {
		t.Fatal("copy not removed")
	}
	q, l = load()
	if len(q.Entries) != 1 {
		t.Fatal(l)
	}
	q.Uncertain = true
	if err = q.save(); err != nil {
		t.Fatal(err)
	}
	q, err = openQueue("test", root)
	if err != nil || !q.Uncertain {
		t.Fatal("lost uncertain write")
	}
}
func TestOfflineConflictDoesNotWrite(t *testing.T) {
	api := newZoteroLocalAPI()
	api.client.Transport = zoteroTestTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" {
			t.Fatal("unexpected write")
		}
		return nil, errors.New("disconnected")
	})
	q := editQueue{Entries: []queuedEdit{{Change: ZoteroChange{Action: "title", Key: "ABCD2345", Name: "new"}}}}
	var e zoteroEditor
	if e.sendHead(api, &q) == nil || q.Uncertain || len(q.Entries) != 1 {
		t.Fatal("lost queue")
	}
}

func TestReconcileDeletedCollection(t *testing.T) {
	for _, tc := range []struct {
		name, server, action string
		present, resolved    bool
	}{
		{"already deleted", "same-server", "trashCollection", false, true},
		{"still exists", "same-server", "trashCollection", true, false},
		{"offline", "", "trashCollection", false, false},
		{"different server", "other-server", "trashCollection", false, false},
		{"other operation", "same-server", "rename", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := &editQueue{dir: t.TempDir(), Server: "same-server", Problem: errZoteroChanged.Error(), Entries: []queuedEdit{{Change: ZoteroChange{Action: tc.action, Key: "ABCD2345", Version: 1}}}}
			if err := q.save(); err != nil {
				t.Fatal(err)
			}
			l := ZoteroLibrary{Server: tc.server}
			if tc.present {
				l.Collections = []ZoteroCollection{{Key: "ABCD2345", Version: 2}}
			}
			if err := q.reconcileCompleted(&l); err != nil {
				t.Fatal(err)
			}
			q.overlay(&l)
			if (len(l.Pending) == 0 && l.SyncError == "") != tc.resolved {
				t.Fatalf("unexpected queue state: pending=%v error=%q", l.Pending, l.SyncError)
			}
			data, err := os.ReadFile(filepath.Join(q.dir, "pending.json"))
			if err != nil {
				t.Fatal(err)
			}
			var saved editQueue
			if err := json.Unmarshal(data, &saved); err != nil {
				t.Fatal(err)
			}
			if (len(saved.Entries) == 0 && saved.Problem == "") != tc.resolved {
				t.Fatal("unexpected persisted queue state")
			}
		})
	}
}

func TestRestoreStagedUntilNativeSyncCatchesUp(t *testing.T) {
	root := syntheticQueueRoot(t)
	l, err := readZoteroSQLite(root)
	if err != nil {
		t.Fatal(err)
	}
	p := l.MissingPDFs[0]
	r := queuedEdit{Change: ZoteroChange{Action: "restore", Key: p.Key, Source: p.Owner, Version: p.AttachmentVersion}, File: p.Filename, Batch: "qa"}
	q := editQueue{dir: t.TempDir(), Root: root, Server: "qa"}
	path := q.path(r)
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	content := []byte("%PDF-1.4 restored")
	if err = os.WriteFile(path, content, 0600); err != nil {
		t.Fatal(err)
	}
	r.Hash, err = digestPDF(path)
	if err != nil {
		t.Fatal(err)
	}
	q.Entries = []queuedEdit{r}
	q.overlay(&l)
	if len(l.MissingPDFs) != 0 || len(l.PDFs) != 3 || l.PDFs[2].Book.Path != path || l.SyncError != "" {
		t.Fatal(l)
	}
	dest := filepath.Join(root, "storage", p.Key, r.File)
	if err = os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(dest, content, 0600); err != nil {
		t.Fatal(err)
	}
	l, err = readZoteroSQLite(root)
	if err != nil {
		t.Fatal(err)
	}
	l.Server = q.Server
	if err = q.reconcileCompleted(&l); err != nil || len(q.Entries) != 0 {
		t.Fatal(err, q)
	}
	if _, err = os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("staged file retained")
	}
	if h, err := digestPDF(dest); err != nil || h != r.Hash {
		t.Fatal("native copy changed")
	}
}
