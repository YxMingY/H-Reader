package book

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestZoteroEditAndConflict(t *testing.T) {
	const server = "instanceTest"
	version, writes, auth := 3, 0, 0
	collections := []string{"AAAAAAAA", "BBBBBBBB"}
	api := newZoteroLocalAPI()
	api.server = server
	api.client.Transport = zoteroTestTransport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Zotero-Server-ID") != server {
			t.Fatal("missing server guard")
		}
		status := 200
		var body any
		switch r.Method {
		case "GET":
			key := r.URL.Path[len(r.URL.Path)-8:]
			body = map[string]any{"version": version, "data": map[string]any{"key": key, "itemType": "book", "collections": collections}}
		case "POST":
			auth++
			body = map[string]any{"key": "test", "remember": false}
		case "PATCH":
			var b struct {
				Version     int
				Collections []string
			}
			if json.NewDecoder(r.Body).Decode(&b) != nil || b.Version != version || r.Header.Get("Zotero-API-Key") != "test" {
				t.Fatal("unguarded edit")
			}
			writes++
			version++
			collections = b.Collections
			status = 204
		default:
			t.Fatal(r.Method)
		}
		b, _ := json.Marshal(body)
		h := http.Header{}
		h.Set("Zotero-Server-ID", server)
		h.Set("Last-Modified-Version", fmt.Sprint(version))
		return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(string(b)))}, nil
	})
	e := new(zoteroEditor)
	change := ZoteroChange{Action: "move", Key: "DDDDDDDD", Source: "AAAAAAAA", Target: "CCCCCCCC", Version: 3}
	r, err := e.apply(api, []ZoteroChange{change}, "")
	if err != nil || r.Undo == "" || strings.Join(collections, ",") != "BBBBBBBB,CCCCCCCC" {
		t.Fatal(r, err, collections)
	}
	u, err := e.apply(api, nil, r.Undo)
	if err != nil || u.Done != 1 || auth != 2 || strings.Join(collections, ",") != "AAAAAAAA,BBBBBBBB" {
		t.Fatal(u, err, collections)
	}
	change.Version = 5
	r, err = e.apply(api, []ZoteroChange{change}, "")
	if err != nil {
		t.Fatal(err)
	}
	version++
	u, _ = e.apply(api, nil, r.Undo)
	if u.Problem == "" || writes != 3 {
		t.Fatal("stale undo", u)
	}
	api.server = "anotherStore"
	if _, err = e.apply(api, nil, r.Undo); err == nil {
		t.Fatal("cross-instance undo")
	}
}
func TestZoteroBatchStopsOnFailure(t *testing.T) {
	for _, status := range []int{401, 403, 412, 428, 500} {
		api := newZoteroLocalAPI()
		api.server = "instanceTest"
		writes := 0
		api.client.Transport = zoteroTestTransport(func(r *http.Request) (*http.Response, error) {
			h := http.Header{}
			h.Set("Zotero-Server-ID", api.server)
			code := 200
			key := r.URL.Path[len(r.URL.Path)-8:]
			body := fmt.Sprintf(`{"version":2,"data":{"itemType":"book","key":%q}}`, key)
			if r.Method != "GET" {
				if r.Method != "PATCH" {
					t.Fatal(r.Method)
				}
				var b map[string]any
				json.NewDecoder(r.Body).Decode(&b)
				if b["deleted"] != true {
					t.Fatal(b)
				}
				writes++
				code = 204
				if writes == 2 {
					code = status
				}
			}
			return &http.Response{StatusCode: code, Header: h, Body: io.NopCloser(strings.NewReader(body))}, nil
		})
		e := zoteroEditor{server: api.server, token: "test", remember: true}
		var changes []ZoteroChange
		for _, k := range []string{"AAAAAAAA", "BBBBBBBB", "CCCCCCCC"} {
			changes = append(changes, ZoteroChange{Action: "trashItem", Key: k, Version: 2})
		}
		r, err := e.apply(api, changes, "")
		if err != nil || r.Done != 1 || r.Problem == "" || writes != 2 || (status == 401 || status == 403) && e.token != "" {
			t.Fatal(status, r, err)
		}
	}
}
