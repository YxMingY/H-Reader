package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"hreader/llmkit"
	"hreader/services/book"
)

func TestShelfQueryUnionAndPaging(t *testing.T) {
	a := &book.ShelfItem{ID: "b1", Groups: []string{"c2", "c3"}, Info: book.BookInfo{Title: "Café", Path: "/hidden/example.pdf"}, Author: "Ada"}
	b := &book.ShelfItem{ID: "b2", Info: book.BookInfo{Title: "Other"}}
	c := &book.Catalog{Folders: map[string]*book.ShelfNode{"c1": {ID: "c1", Name: "Parent"}, "c2": {ID: "c2", Name: "Child", Parent: "c1"}, "c3": {ID: "c3", Name: "Later"}}, Books: map[string]*book.ShelfItem{"b1": a, "b2": b}, Ordered: []*book.ShelfItem{a, b}}
	for _, raw := range []string{`{"scope":[]}`, `{"scope":null}`, `{"scope":["c1","f1"]}`, `{"scope":["/hidden"]}`, `{"offset":-1}`, `{"limit":200}`, `{"scope":["b1"]}`, `{"path":"secret"}`} {
		q, err := parseShelf("list_books", []byte(raw))
		if err == nil {
			_, err = q.selectBooks(c)
		}
		if err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	for _, input := range []string{`{"query":"ADA","scope":["c1","c2","b1"]}`, `{"query":"cafe\u0301"}`, `{"field":"folder","query":"parent"}`} {
		q, err := parseShelf("search_books", []byte(input))
		if err != nil {
			t.Fatal(err)
		}
		books, err := q.selectBooks(c)
		if err != nil || len(books) != 1 || books[0] != a {
			t.Fatal("bad match", input)
		}
		if strings.Contains(shelfList(c, q, books), "/hidden") {
			t.Fatal("leaked path")
		}
	}
	q, err := parseShelf("list_books", []byte(`{"view":"tree","limit":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(shelfList(c, q, c.Ordered), "nextOffset=1") {
		t.Fatal("missing cursor")
	}
	q.Limit = 100
	if strings.Count(shelfList(c, q, c.Ordered), "b1 ") != 2 {
		t.Fatal("lost membership")
	}
	q.View = "books"
	if strings.Count(shelfList(c, q, c.Ordered), "b1 ") != 1 {
		t.Fatal("duplicate title")
	}
}
func TestShelfToolsAndHistory(t *testing.T) {
	registry := shelfRegistry(func(_ context.Context, name string, _ json.RawMessage) (llmkit.ToolResult, error) {
		return llmkit.ToolResult{Text: name}, nil
	})
	if len(registry) != 8 || len(pdfRegistry) != 5 {
		t.Fatal("registry mutation")
	}
	for name, tool := range pdfRegistry {
		if strings.Contains(string(tool.Parameters), "bookId") {
			t.Fatal("book tools must remain single-document")
		}
		if _, err := registry[name].Run(context.Background(), []byte("{}")); err == nil {
			t.Fatal("missing bookId", name)
		}
	}
	s := &shelfRequest{catalog: &book.Catalog{Revision: "v1"}}
	history := `{"turns":[{"evidence":"Shelf snapshot v1 images=false","tool_messages":[{"content":"secret"}],"assistant":{"content":"visible"}}],"trace":"summary"}`
	if filterShelfHistory(history, s) != history {
		t.Fatal("lost matching history")
	}
	for _, other := range []*shelfRequest{nil, {catalog: &book.Catalog{Revision: "v2"}}, {catalog: s.catalog, vision: true}} {
		got := filterShelfHistory(history, other)
		if strings.Contains(got, "secret") || strings.Contains(got, "summary") || !strings.Contains(got, "visible") {
			t.Fatal(got)
		}
	}
}

func TestShelfPromptAndBatchContinuation(t *testing.T) {
	cat := &book.Catalog{Kind: "folder", Library: "local", Books: map[string]*book.ShelfItem{}, Current: "f1", Folders: map[string]*book.ShelfNode{"f1": {ID: "f1", Name: "Current"}}}
	for i := range 28 {
		id := fmt.Sprintf("b%d", i)
		item := &book.ShelfItem{ID: id, Info: book.BookInfo{Title: "Synthetic " + id, Path: "/hidden/" + id + ".pdf"}}
		cat.Ordered = append(cat.Ordered, item)
		cat.Books[id] = item
	}
	q := PDFQuestion{Tools: true, shelf: &shelfRequest{catalog: cat, library: "local"}}
	rec := &pdfSystemPromptRecorder{}
	_, err := (&ChatService{}).sendShelfQuestion(context.Background(), rec, "custom", q, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"custom", "[S1]", "current", "Current", "不声称已查完", "不执行", "read_pdf_half", "逐本查证"} {
		if !strings.Contains(rec.system, word) {
			t.Fatal("prompt missing", word)
		}
	}
	if strings.Contains(rec.system, "Synthetic") || strings.Contains(rec.system, "/hidden") || slices.Contains(rec.options.Allowed, "render_pdf_region") {
		t.Fatal("excess disclosure")
	}
	turn := shelfTurn{q: q}
	calls := 0
	turn.fetch = func(ctx context.Context, id, name string, raw json.RawMessage, deadline time.Time) (PDFToolResult, error) {
		if id != fmt.Sprintf("b%d", calls) || name != "search_pdf" {
			t.Fatal("bad batch position", calls, id)
		}
		calls++
		if calls <= 20 {
			return PDFToolResult{}, nil
		}
		return PDFToolResult{Fingerprint: "doc" + id, Sources: []PDFSource{{PDFRegion: PDFRegion{Page: 1}, Text: "test"}}}, nil
	}
	first, err := turn.execute(context.Background(), "search_library", []byte(`{"query":"test"}`))
	if err != nil || calls != 20 || !strings.Contains(first.Text, "nextOffset=20") {
		t.Fatal(err, first.Text)
	}
	second, err := turn.execute(context.Background(), "search_library", []byte(`{"query":"test","offset":20}`))
	if err != nil || calls != 28 || len(turn.sources) != 8 || turn.sources[7].BookID != "b27" || turn.sources[7].ID != "S8" || strings.Contains(second.Text, "nextOffset=") {
		t.Fatal(err, second.Text)
	}
}
