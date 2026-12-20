package book

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func TestOfflineLocalVersion(t *testing.T) {
	home := t.TempDir()
	for _, k := range []string{"HOME", "APPDATA", "XDG_CONFIG_HOME"} {
		t.Setenv(k, home)
	}
	root := syntheticQueueRoot(t)
	db, err := sql.Open("sqlite", filepath.Join(root, "zotero.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`
 ALTER TABLE collections ADD COLUMN clientVersion INTEGER DEFAULT 43;
 ALTER TABLE items ADD COLUMN clientVersion INTEGER DEFAULT 42;
 UPDATE items SET version=1852;
 UPDATE items SET clientVersion=41 WHERE itemID=10;
 UPDATE collections SET version=1851;
 `)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	lib, err := readZoteroSQLite(root)
	if err != nil {
		t.Fatal(err)
	}
	p := lib.PDFs[0]
	if p.AttachmentVersion != 42 || lib.folder("ABCD2345").Version != 43 || lib.Targets[0].Version != 41 {
		t.Errorf("attachment=%d collection=%d target=%d", p.AttachmentVersion, lib.folder("ABCD2345").Version, lib.Targets[0].Version)
	}
	e := zoteroEditor{token: "test", remember: true}
	_, err = e.offlineChange("qa", root, []ZoteroChange{{Action: "title", Key: p.Owner, Version: p.OwnerVersion, Name: "edited"}}, "")
	if err != nil {
		t.Fatal(err)
	}
	q, err := openQueue("qa", root)
	if err != nil {
		t.Fatal(err)
	}
	api := newZoteroLocalAPI()
	version, writes := 42, 0
	api.client.Transport = zoteroTestTransport(func(r *http.Request) (*http.Response, error) {
		status := 200
		body := fmt.Sprintf(`{"version":%d,"data":{"itemType":"book","key":"PARENT00","title":"Zotero title"}}`, version)
		if r.Method != "GET" {
			b, _ := io.ReadAll(r.Body)
			if r.Method != "PATCH" || !strings.Contains(string(b), `"version":41`) || version != 41 {
				t.Fatalf("unexpected write: %s", b)
			}
			writes++
			status = 204
		}
		return &http.Response{StatusCode: status, Header: http.Header{"Last-Modified-Version": {"42"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	if err = e.sendHead(api, q); !errors.Is(err, errZoteroChanged) || writes != 0 || len(q.Entries) != 1 {
		t.Fatalf("real conflict: %v, writes %d", err, writes)
	}
	version = 41
	t.Logf("queued version=%d, unchanged API version=%d", q.Entries[0].Change.Version, version)
	if err = e.sendHead(api, q); err != nil || writes != 1 || len(q.Entries) != 0 {
		t.Fatalf("unchanged item: %v, writes %d", err, writes)
	}
}
