package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hreader/services/book"
	"hreader/services/config"
	"hreader/services/storage"
)

func TestGlobalShelfIsolation(t *testing.T) {
	root, _ := isolatedAPIConfig(t)
	c := &ChatService{Books: &book.BookService{}}
	paths := map[string]string{}
	var keys []string
	for _, name := range []string{"A", "B"} {
		dir := filepath.Join(root, name)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "Shared.pdf")
		if err := os.WriteFile(path, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		entry, err := c.Books.AddLibrary("folder", dir)
		if err != nil {
			t.Fatal(err)
		}
		paths[entry.ID] = path
		keys = append(keys, entry.ID)
	}
	ctx := context.Background()
	s := &shelfRequest{}
	if _, err := c.globalCatalog(ctx, s); err == nil {
		t.Fatal("default access")
	}
	prefs := &config.PreferenceService{}
	grants := map[string]string{"shelfAI/global": "true"}
	if err := prefs.Save(grants); err != nil {
		t.Fatal(err)
	}
	cat, err := c.globalCatalog(ctx, s)
	if err != nil || len(cat.Books) != 2 {
		t.Fatal(cat, err)
	}
	s.catalog = cat
	turn := shelfTurn{service: c, q: PDFQuestion{Tools: true, shelf: s}}
	turn.fetch = func(ctx context.Context, id, name string, args json.RawMessage, deadline time.Time) (PDFToolResult, error) {
		data, err := s.read(id)
		return PDFToolResult{Fingerprint: string(data), PageCount: 1, Sources: []PDFSource{{PDFRegion: PDFRegion{Page: 1}, Text: string(data)}}}, err
	}
	tools := shelfOptions(turn.q, "", turn.execute).Registry
	run := func(name, args string) string {
		t.Helper()
		r, err := tools[name].Run(ctx, []byte(args))
		if err != nil {
			t.Fatal(name, err)
		}
		return r.Text
	}
	if got := run("list_libraries", "{}"); !strings.Contains(got, "2 个书库") {
		t.Fatal(got)
	}
	if got := run("search_books", `{"query":"Shared"}`); !strings.Contains(got, "2 份 PDF") {
		t.Fatal(got)
	}
	run("search_library", `{"query":"test"}`)
	for _, b := range cat.Ordered {
		run("read_pdf_pages", fmt.Sprintf(`{"bookId":%q,"pages":[1]}`, b.ID))
	}
	if len(turn.sources) != 4 || turn.sources[0].ShelfID == turn.sources[1].ShelfID {
		t.Fatal(turn.sources)
	}
	for _, src := range turn.sources {
		info, err := c.ResolveShelfSource(src.ShelfID, src.BookID)
		if err != nil || info.Path != paths[src.ShelfID] || src.ShelfName != src.DocumentID {
			t.Fatal(src, info, err)
		}
	}
	a, _ := c.catalog(ctx, keys[0], "")
	b, _ := c.catalog(ctx, keys[1], "")
	scoped := shelfTurn{q: PDFQuestion{shelf: &shelfRequest{library: keys[0], catalog: a}}}
	for name, args := range map[string]string{
		"list_libraries": "{}",
		"search_books":   fmt.Sprintf(`{"query":"Shared","scope":[%q,%q]}`, a.Ordered[0].ID, b.Ordered[0].ID),
		"read_pdf_pages": fmt.Sprintf(`{"bookId":%q,"pages":[1]}`, b.Ordered[0].ID),
	} {
		if _, err := scoped.execute(ctx, name, []byte(args)); err == nil {
			t.Fatal("cross-library call", name)
		}
	}
	grants["shelfAI/"+keys[1]] = "false"
	if err := prefs.Save(grants); err != nil {
		t.Fatal(err)
	}
	restricted, err := c.globalCatalog(ctx, &shelfRequest{})
	if err != nil || len(restricted.Books) != 1 || restricted.Revision == cat.Revision {
		t.Fatal(restricted, err)
	}
}

func TestLegacyShelfHistoryInGlobalSession(t *testing.T) {
	legacyAPIConfig(t)
	dir, _ := storage.Path("data", "library", "chat", "sessions")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	id := "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	original := fmt.Sprintf(`{"schema_version":1,"session_id":%q,"scope_type":"library","title":"Legacy","message_count":2,"messages":[{"role":"user","content":"saved question"},{"role":"assistant","content":"saved answer"}]}`, id)
	path := filepath.Join(dir, id+".json")
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	if err := config.InitializeStorage(); err != nil {
		t.Fatal(err)
	}
	c := &ChatService{}
	for range 2 {
		d, err := c.LoadSession("library", "", id)
		if err != nil || d.Summary.Title != "Legacy" || len(d.Messages) != 2 || d.Messages[0].Content != "saved question" || d.Messages[1].Content != "saved answer" {
			t.Fatal(d, err)
		}
	}
	if _, err := c.LoadSession("library", "A", id); err == nil {
		t.Fatal("legacy session leaked")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != original {
		t.Fatal("original changed", err)
	}
}

func TestGlobalRemoteRevocation(t *testing.T) {
	isolatedAPIConfig(t)
	prefs := &config.PreferenceService{}
	if err := prefs.Save(map[string]string{"shelfAI/global": "true"}); err != nil {
		t.Fatal(err)
	}
	granted := true
	bridge := &RemoteBridge{
		Sources: func(context.Context) ([]LibrarySource, int) {
			if !granted {
				return nil, 0
			}
			return []LibrarySource{{Key: "peer/lib", Name: "Papers", Device: "QA"}}, 0
		},
		Allowed: func(_ context.Context, peer, library string) bool {
			return granted && peer == "peer" && library == "lib"
		},
		Catalog: func(_ context.Context, peer, library, folder string) (*book.Catalog, error) {
			if !granted {
				return nil, fmt.Errorf("denied")
			}
			return book.RemoteCatalog(library, folder, []book.ZoteroPDF{{Filename: "a.pdf", Book: book.BookInfo{Title: "Remote"}}}, nil, false), nil
		},
	}
	c := &ChatService{Books: &book.BookService{}, Remote: bridge}
	ctx := context.Background()
	s := &shelfRequest{}
	cat, err := c.globalCatalog(ctx, s)
	if err != nil || len(cat.Ordered) != 1 {
		t.Fatal(cat, err)
	}
	s.catalog = cat
	turn := shelfTurn{service: c, q: PDFQuestion{Tools: true, shelf: s}}
	calls := 0
	turn.fetch = func(context.Context, string, string, json.RawMessage, time.Time) (PDFToolResult, error) {
		calls++
		granted = false
		return PDFToolResult{Fingerprint: "cached", Sources: []PDFSource{{Text: "cached"}}}, nil
	}
	id := cat.Ordered[0].ID
	args := []byte(fmt.Sprintf(`{"bookId":%q,"pages":[1]}`, id))
	for range 2 {
		if _, err := turn.execute(ctx, "read_pdf_pages", args); err == nil {
			t.Fatal("returned revoked content")
		}
	}
	if calls != 1 || len(turn.sources) != 0 {
		t.Fatal(calls, turn.sources)
	}
	if _, err := turn.execute(ctx, "list_libraries", []byte("{}")); err == nil {
		t.Fatal("stale catalog")
	}
	key, _, native := s.source(id)
	if _, err := c.ResolveShelfSource(key, native); err == nil {
		t.Fatal("revoked citation")
	}
	next, err := c.globalCatalog(ctx, &shelfRequest{})
	if err != nil || len(next.Books) != 0 || next.Revision == cat.Revision {
		t.Fatal(next, err)
	}
}
