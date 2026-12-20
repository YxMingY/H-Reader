package book

import (
	"crypto/md5"
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSameAccountAndMissingAttachment(t *testing.T) {
	root := syntheticQueueRoot(t)
	db, err := sql.Open("sqlite", filepath.Join(root, "zotero.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	secret := []byte("test-link")
	if AccountProof(root, secret) != "" {
		t.Fatal("matched anonymous library")
	}
	if _, err = db.Exec("CREATE TABLE settings(setting TEXT,key TEXT,value TEXT); INSERT INTO settings VALUES('account','userID','123')"); err != nil {
		t.Fatal(err)
	}
	proof := AccountProof(root, secret)
	if proof == "" || proof == AccountProof(root, []byte("other-link")) {
		t.Fatal("proof not link specific")
	}
	if _, err = db.Exec("UPDATE settings SET value='456'"); err != nil {
		t.Fatal(err)
	}
	if proof == AccountProof(root, secret) {
		t.Fatal("different account matched")
	}
	l, err := readZoteroSQLite(root)
	if err != nil || len(l.MissingPDFs) != 1 || l.MissingPDFs[0].Key != "ATTACH03" {
		t.Fatal(err, l.MissingPDFs)
	}
}

func TestRestoreUsesExistingKeyAndRejectsConflicts(t *testing.T) {
	const name = "Missing.pdf"
	const key = "ATTACH03"
	const upload = "0123456789abcdef0123456789abcdef"
	const content = "%PDF-1.7 test"
	root := t.TempDir()
	src := filepath.Join(root, "cache.pdf")
	if err := os.WriteFile(src, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(root, "storage", key, name)
	if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		t.Fatal(err)
	}
	sum := fmt.Sprintf("%x", md5.Sum([]byte(content)))
	expected := strings.Repeat("f", 32)
	api := newZoteroLocalAPI()
	e := zoteroEditor{token: "test", remember: true}
	writes := 0
	api.client.Transport = zoteroTestTransport(func(r *http.Request) (*http.Response, error) {
		status := 200
		body := ""
		switch r.Method + " " + r.URL.Path {
		case "GET /api/users/0/items/" + key:
			body = fmt.Sprintf(`{"version":7,"data":{"key":"ATTACH03","itemType":"attachment","linkMode":"imported_file","filename":"Missing.pdf","md5":"%s"}}`, expected)
		case "POST /api/users/0/items/" + key + "/file":
			if r.Header.Get("If-Match") != sum || r.Header.Get("If-None-Match") != "" {
				t.Fatal("unexpected guard")
			}
			writes++
			if r.FormValue("upload") == "" {
				if r.Form.Get("filename") != name {
					t.Fatal("wrong filename")
				}
				body = `{"uploadKey":"` + upload + `"}`
			} else {
				status = 204
			}
		case "POST /api/local/uploads/" + upload:
			data, err := io.ReadAll(r.Body)
			if err != nil || string(data) != content {
				t.Fatal("upload")
			}
			if err = os.WriteFile(dest, data, 0600); err != nil {
				t.Fatal(err)
			}
			status = 201
		default:
			t.Fatal("unexpected API operation", r.Method, r.URL)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	c := ZoteroChange{Action: "restore", Key: key, Source: key, Version: 7}
	if err := e.restorePDF(api, root, c, src, name); err == nil || writes != 0 {
		t.Fatal("conflicting hash")
	}
	expected = sum
	if err := e.restorePDF(api, root, c, src, name); err != nil || writes != 2 {
		t.Fatal(err, writes)
	}
	if err := e.restorePDF(api, root, c, src, name); err == nil || writes != 2 {
		t.Fatal("overwrote existing file")
	}
}
