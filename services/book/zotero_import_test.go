package book

import (
	"crypto/md5"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestImportNativeAttachment(t *testing.T) {
	const key = "ABCD1234"
	const collection = "BOOK1234"
	const upload = "0123456789abcdef0123456789abcdef"
	const pdf = "%PDF-1.7\n\x00\xff"
	root := t.TempDir()
	src := filepath.Join(root, "文 献.pdf")
	dest := filepath.Join(root, "storage", key, filepath.Base(src))
	if err := os.WriteFile(src, []byte(pdf), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := importSource(src)
	if err != nil {
		t.Fatal(err)
	}
	api := newZoteroLocalAPI()
	api.server = "instanceTest"
	auth, forms := 0, 0
	api.client.Transport = zoteroTestTransport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Zotero-Server-ID") != api.server || r.URL.Host != "127.0.0.1:23119" {
			t.Fatal("unexpected destination")
		}
		h := http.Header{}
		h.Set("Zotero-Server-ID", api.server)
		code := 200
		body := ""
		token := r.Header.Get("Zotero-API-Key")
		switch r.Method + " " + r.URL.Path {
		case "POST /api/local/authorize":
			auth++
			body = `{"key":"once","remember":false}`
		case "POST /api/users/0/items":
			var data []struct {
				ItemType, LinkMode, Filename string
				Collections                  []string
			}
			if token != "once" || json.NewDecoder(r.Body).Decode(&data) != nil || len(data) != 1 || data[0].ItemType != "attachment" || data[0].LinkMode != "imported_file" || data[0].Filename != info.Name() || strings.Join(data[0].Collections, ",") != collection {
				t.Fatal(data)
			}
			body = `{"success":{"0":"ABCD1234"}}`
		case "POST /api/users/0/items/ABCD1234/file":
			forms++
			if token != "once" || r.Header.Get("If-None-Match") != "*" || r.ParseForm() != nil {
				t.Fatal("file guard")
			}
			if forms == 1 {
				if r.Form.Get("md5") != fmt.Sprintf("%x", md5.Sum([]byte(pdf))) || r.Form.Get("filename") != info.Name() {
					t.Fatal(r.Form)
				}
				body = `{"uploadKey":"` + upload + `","url":"https://invalid.example"}`
			} else {
				if r.Form.Get("upload") != upload {
					t.Fatal(r.Form)
				}
				code = 204
			}
		case "POST /api/local/uploads/" + upload:
			b, err := io.ReadAll(r.Body)
			if err != nil || string(b) != pdf || token != "" || r.ContentLength != info.Size() {
				t.Fatal("upload")
			}
			if err = os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(dest, b, 0600); err != nil {
				t.Fatal(err)
			}
			code = 201
		case "GET /api/users/0/items/ABCD1234":
			body = `{"version":5,"data":{"key":"ABCD1234","itemType":"attachment","linkMode":"imported_file","filename":"文 献.pdf","collections":["BOOK1234"]}}`
		case "GET /api/users/0/items/ABCD1234/file":
			code = 302
			location := url.URL{Scheme: "file", Path: filepath.ToSlash(dest)}
			h.Set("Location", location.String())
		default:
			t.Fatal(r.URL.Path)
		}
		return &http.Response{StatusCode: code, Header: h, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	e := new(zoteroEditor)
	item, err := e.importAttachment(api, root, collection, src, info)
	if err != nil || item.key != key || item.version != 5 || item.path != dest || auth != 3 || forms != 2 {
		t.Fatal(item, err, auth, forms)
	}
}

func TestZoteroImportStopsOnFailure(t *testing.T) {
	src := filepath.Join(t.TempDir(), "test.pdf")
	if err := os.WriteFile(src, []byte("%PDF-1.7"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := importSource(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		code, step int
		want       string
	}{{403, 1, "授权"}, {429, 1, "17 秒"}, {412, 3, "ABCD1234"}, {500, 4, "无法确认"}, {401, 5, "授权"}} {
		api := newZoteroLocalAPI()
		api.server = "instanceTest"
		calls := 0
		api.client.Transport = zoteroTestTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			h := http.Header{}
			h.Set("Zotero-Server-ID", api.server)
			h.Set("Retry-After", "17")
			code := 200
			body := ""
			if calls == tc.step {
				code = tc.code
			} else {
				switch calls {
				case 1:
					body = `{"key":"test","remember":true}`
				case 2:
					body = `{"success":{"0":"ABCD1234"}}`
				case 3:
					body = `{"uploadKey":"0123456789abcdef0123456789abcdef"}`
				case 4:
					code = 201
				default:
					t.Fatal("unexpected retry")
				}
			}
			return &http.Response{StatusCode: code, Header: h, Body: io.NopCloser(strings.NewReader(body))}, nil
		})
		item, err := new(zoteroEditor).importAttachment(api, t.TempDir(), "", src, info)
		if err == nil || !strings.Contains(err.Error(), tc.want) || calls != tc.step || item.info != nil {
			t.Fatal(tc, item, err, calls)
		}
	}
}
