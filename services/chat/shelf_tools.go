package chat

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"hreader/llmkit"
	"hreader/services/book"

	"github.com/wailsapp/wails/v3/pkg/application"
)

//go:embed shelf_prompt.txt
var shelfPrompt string

type shelfRequest struct {
	global          *globalShelf
	library, folder string
	catalog         *book.Catalog
	vision          bool
	changed         bool
}

func (c *ChatService) StreamShelfSessionQuestion(library, folder string, q PDFQuestion) error {
	if library == "" && folder != "" || c.Books == nil || !q.Tools {
		return errors.New("请先选择并允许查阅当前书库")
	}
	q.BookPath = ""
	q.Anchor = nil
	q.Anchors = nil
	q.Initial = nil
	q.shelf = &shelfRequest{library: library, folder: folder, vision: q.Vision}
	return c.streamSessionQuestion("library", library, q, false)
}

// A bridge request can read only the document of an outstanding tool call.
func (c *ChatService) LoadShelfPDF(requestID, callID string) ([]byte, error) {
	if v, ok := c.pdfCalls.Load([2]string{requestID, callID}); ok {
		p := v.(*pdfPendingCall)
		if p.shelf != nil {
			return p.shelf.read(p.documentID)
		}
	}
	return nil, errors.New("DENIED")
}
func (c *ChatService) ResolveShelfSource(library, id string) (book.BookInfo, error) {
	cat, err := c.catalog(context.Background(), library, "")
	if err == nil && cat.Books[id] != nil {
		if cat.Fetch != nil {
			info := cat.Books[id].Info
			info.Path, err = cat.Fetch(info.ID)
			return info, err
		}
		if err = cat.Validate(id); err == nil {
			return cat.Books[id].Info, nil
		}
	}
	return book.BookInfo{}, errors.New("引用文件已移动、更新或不可用")
}

func (s *shelfRequest) marker() string {
	if s == nil {
		return ""
	}
	return fmt.Sprintf("Shelf snapshot %s images=%t", s.catalog.Revision, s.vision)
}

// Strip tool data before both normal prompt construction and tool recall.
func filterShelfHistory(history string, s *shelfRequest) string {
	if history == "" {
		return ""
	}
	var state map[string]json.RawMessage
	var turns []map[string]json.RawMessage
	if json.Unmarshal([]byte(history), &state) != nil || json.Unmarshal(state["turns"], &turns) != nil {
		return ""
	}
	changed := false
	for _, t := range turns {
		var tag string
		_ = json.Unmarshal(t["evidence"], &tag)
		if s != nil && strings.HasPrefix(tag, "Shelf snapshot ") {
			s.changed = !strings.HasPrefix(tag, "Shelf snapshot "+s.catalog.Revision+" ")
		}
		if s == nil || tag != s.marker() {
			if tag != "" || t["tool_messages"] != nil {
				changed = true
			}
			delete(t, "tool_messages")
			delete(t, "evidence")
		}
	}
	if !changed {
		return history
	}
	data, _ := json.Marshal(map[string]any{"turns": turns})
	return string(data)
}

func shelfRegistry(execute func(context.Context, string, json.RawMessage) (llmkit.ToolResult, error)) llmkit.ToolRegistry {
	registry := llmkit.ToolRegistry{}
	register := func(t llmkit.Tool) {
		t.Run = func(ctx context.Context, raw json.RawMessage) (llmkit.ToolResult, error) {
			if len(raw) > 4096 {
				return llmkit.ToolResult{}, errors.New("INVALID_ARGUMENT")
			}
			if _, pdf := pdfRegistry[t.Name]; pdf {
				var schema struct {
					Properties map[string]json.RawMessage
					Required   []string
				}
				var fields map[string]json.RawMessage
				if json.Unmarshal(t.Parameters, &schema) != nil || json.Unmarshal(raw, &fields) != nil {
					return llmkit.ToolResult{}, errors.New("INVALID_ARGUMENT")
				}
				for k, v := range fields {
					if schema.Properties[k] == nil || string(v) == "null" {
						return llmkit.ToolResult{}, errors.New("INVALID_ARGUMENT")
					}
				}
				for _, k := range schema.Required {
					if fields[k] == nil {
						return llmkit.ToolResult{}, errors.New("INVALID_ARGUMENT")
					}
				}
			}
			return execute(ctx, t.Name, raw)
		}
		if err := registry.Register(t); err != nil {
			panic(err)
		}
	}
	for _, t := range pdfRegistry {
		var schema struct {
			Properties map[string]any `json:"properties"`
			Required   []string       `json:"required"`
		}
		if err := json.Unmarshal(t.Parameters, &schema); err != nil {
			panic(err)
		}
		schema.Properties["bookId"] = map[string]string{"type": "string", "description": "PDF ID from the current shelf"}
		if t.Name == "search_pdf" {
			t.Description = "Find literal text in one book. Resume with startPage=nextPage and offset=nextOffset."
			schema.Properties["startPage"] = map[string]any{"type": "integer", "minimum": 1}
			schema.Properties["offset"] = map[string]any{"type": "integer", "minimum": 0}
		}
		t.Parameters, _ = json.Marshal(map[string]any{"type": "object", "additionalProperties": false, "properties": schema.Properties, "required": append(schema.Required, "bookId")})
		register(t)
	}
	for _, name := range []string{"list_books", "search_books", "search_library"} {
		props := map[string]any{"scope": map[string]any{"type": "array", "items": map[string]string{"type": "string"}, "minItems": 1, "maxItems": 100, "description": "Union of returned library, book, folder or collection IDs including descendants. Omit for entire permitted scope."}, "offset": map[string]any{"type": "integer", "minimum": 0}}
		required := []string{}
		maxLimit := 100
		desc := "Browse shelf. Default folders; books lists unique titles; tree includes memberships. depth applies to folders/tree only."
		if name == "list_books" {
			props["view"] = map[string]any{"type": "string", "enum": []string{"folders", "books", "tree"}}
			props["depth"] = map[string]any{"type": "integer", "minimum": 1, "maximum": 20}
		} else {
			required = append(required, "query")
			props["query"] = map[string]any{"type": "string", "minLength": 1, "maxLength": 200}
			if name == "search_books" {
				desc = "Search book metadata by substring."
				props["field"] = map[string]any{"type": "string", "enum": []string{"all", "title", "filename", "folder", "author", "year"}}
			} else {
				desc = "Search literal text across PDFs, up to 20 books per batch. Use nextOffset for remaining books; search_pdf for more hits in one book."
				maxLimit = 50
			}
		}
		props["limit"] = map[string]any{"type": "integer", "minimum": 1, "maximum": maxLimit}
		params, _ := json.Marshal(map[string]any{"type": "object", "additionalProperties": false, "properties": props, "required": required})
		register(llmkit.Tool{Name: name, Description: desc, Parameters: params})
	}
	return registry
}

func shelfOptions(q PDFQuestion, marker string, run func(context.Context, string, json.RawMessage) (llmkit.ToolResult, error)) llmkit.ToolStreamOptions {
	opts := pdfStreamOptions(q, marker)
	opts.Registry = shelfRegistry(run)
	if q.shelf != nil && q.shelf.library == "" {
		opts.Registry["list_libraries"] = llmkit.Tool{
			Name: "list_libraries", Description: "List accessible libraries and their IDs. Optional name or device substring.",
			Parameters: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"query":{"type":"string","maxLength":200},"offset":{"type":"integer","minimum":0},"limit":{"type":"integer","minimum":1,"maximum":100}}}`),
			Run: func(ctx context.Context, raw json.RawMessage) (llmkit.ToolResult, error) {
				return run(ctx, "list_libraries", raw)
			},
		}
		opts.Allowed = append(opts.Allowed, "list_libraries")
	}
	opts.Allowed = append(opts.Allowed, "list_books", "search_books", "search_library")
	return opts
}

type shelfTurn struct {
	service   *ChatService
	q         PDFQuestion
	sources   []PDFSource
	calls     int
	progress  func(llmkit.ToolStreamProgress)
	restarted map[string]bool
	fetch     func(context.Context, string, string, json.RawMessage, time.Time) (PDFToolResult, error)
}

func (c *ChatService) sendShelfQuestion(ctx context.Context, conv pdfToolConversation, role string, q PDFQuestion, cb llmkit.StreamCallback, progress func(llmkit.ToolStreamProgress)) ([]PDFSource, error) {
	cat := q.shelf.catalog
	location := groupPath(cat, cat.Current)
	if cat.Current == "" {
		location = "全部"
	}
	meta, _ := json.Marshal(map[string]any{"type": cat.Kind, "books": len(cat.Books), "folders": len(cat.Folders), "missing": cat.Missing, "current": cat.Current, "name": cleanShelf(location, 400)})
	conv.SetSystemPrompt(role + "\n\n" + shelfPrompt + string(meta))
	turn := &shelfTurn{service: c, q: q, progress: progress}
	turn.fetch = turn.read
	opts := shelfOptions(q, q.shelf.marker(), turn.execute)

	opts.OnProgress = progress
	err := conv.SendToolStream(ctx, opts, cb)
	return turn.sources, err
}
func (t *shelfTurn) read(ctx context.Context, id, name string, args json.RawMessage, deadline time.Time) (PDFToolResult, error) {
	if ctx.Err() != nil {
		return PDFToolResult{}, ctx.Err()
	}
	t.calls++
	key := [2]string{t.q.RequestID, strconv.Itoa(t.calls)}
	p := &pdfPendingCall{shelf: t.q.shelf, documentID: id, result: make(chan PDFToolResult, 1)}
	t.service.pdfCalls.Store(key, p)
	defer t.service.pdfCalls.Delete(key)
	application.Get().Event.Emit("chat_pdf_tool_request:"+key[0], map[string]any{"requestId": key[0], "callId": key[1], "documentId": id, "name": name, "args": args, "deadline": deadline.UnixMilli()})
	timer := time.NewTimer(time.Until(deadline.Add(10 * time.Second)))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return PDFToolResult{}, ctx.Err()
	case <-timer.C:
		return PDFToolResult{}, errors.New("TIMEOUT")
	case r := <-p.result:
		if r.Error != "" || r.Fingerprint == "" || len(r.Image) > 2000000 {
			return PDFToolResult{}, errors.New("UNAVAILABLE")
		}
		if name != "render_pdf_region" || !t.q.Vision {
			r.Image = ""
		}
		return r, nil
	}
}
func (t *shelfTurn) evidence(ctx context.Context, b *book.ShelfItem, name string, r PDFToolResult) llmkit.ToolResult {
	text, saved := newPDFLocations(r.Fingerprint).toolSources(ctx, name, r, len(t.sources))
	for i := range saved {
		saved[i].ShelfID, saved[i].ShelfName, saved[i].BookID = t.q.shelf.source(b.ID)
		saved[i].BookTitle = b.Info.Title
		saved[i].Text = cleanShelf(r.Sources[i].Text, 240)
	}
	t.sources = append(t.sources, saved...)
	if len(saved) == 0 {
		r.Image = ""
	}
	if r.NextPage > 0 {
		text += fmt.Sprintf(" nextPage=%d nextOffset=%d", r.NextPage, r.NextOffset)
	}
	return llmkit.ToolResult{Text: text + " " + r.Notice, Image: r.Image}
}
func (t *shelfTurn) execute(ctx context.Context, name string, raw json.RawMessage) (llmkit.ToolResult, error) {
	cat := t.q.shelf.catalog
	var empty llmkit.ToolResult
	if len(raw) > 4096 {
		return empty, errors.New("INVALID_ARGUMENT")
	}
	if name == "list_books" || name == "search_books" || name == "search_library" || name == "list_libraries" {
		g := t.q.shelf.global
		if g != nil {
			for _, key := range g.remoteKeys {
				if !t.authorized(ctx, key) {
					return empty, errors.New("LIBRARY_CHANGED")
				}
			}
		}
		q, err := parseShelf(name, raw)
		if err != nil {
			return empty, err
		}
		if t.q.shelf.changed {
			key := name + "|" + q.Field + "|" + q.View + "|" + q.Query + "|" + strings.Join(q.Scope, ",")
			if q.Offset > 0 && !t.restarted[key] {
				return empty, errors.New("LIBRARY_CHANGED: restart at offset 0")
			}
			if t.restarted == nil {
				t.restarted = map[string]bool{}
			}
			t.restarted[key] = true
		}
		var notice string
		if g != nil && g.failed > 0 {
			notice = fmt.Sprintf("有 %d 个书库或设备无法访问，检索范围不完整。\n", g.failed)
		}
		if name == "list_libraries" {
			if g == nil {
				return empty, errors.New("DENIED")
			}
			return llmkit.ToolResult{Text: notice + g.list(q)}, nil
		}
		books, err := q.selectBooks(cat)
		if err != nil {
			return empty, err
		}
		if name == "search_library" {
			result, err := t.search(ctx, q, books)
			result.Text = notice + result.Text
			return result, err
		}
		return llmkit.ToolResult{Text: notice + shelfList(cat, q, books)}, nil
	}
	var args struct{ BookID string }
	if json.Unmarshal(raw, &args) != nil || cat.Books[args.BookID] == nil {
		return empty, errors.New("STALE_ID")
	}
	b := cat.Books[args.BookID]
	if name == "render_pdf_region" && !t.q.Vision {
		return empty, errors.New("DENIED")
	}
	timeout := 5 * time.Second
	if name == "search_pdf" || name == "read_pdf_pages" {
		timeout = 20 * time.Second
	}
	r, err := t.fetchChecked(ctx, b.ID, name, raw, time.Now().Add(timeout))
	if err != nil {
		return empty, err
	}
	var result llmkit.ToolResult
	if name == "get_pdf_outline" {
		result, err = outlineResult(ctx, r.Outline)
	} else {
		result = t.evidence(ctx, b, name, r)
	}
	result.Text = t.q.shelf.label(b.ID) + fmt.Sprintf("[%s] %s (%d pages)\n%s", b.ID, cleanShelf(b.Info.Title, 200), r.PageCount, result.Text)
	return result, err
}

func (t *shelfTurn) search(ctx context.Context, q shelfQuery, books []*book.ShelfItem) (llmkit.ToolResult, error) {
	deadline := time.Now().Add(20 * time.Second)
	var out strings.Builder
	i, hits, matched, failed, partial := min(q.Offset, len(books)), 0, 0, 0, 0
	start := i
	for ; i < len(books) && i-start < 20 && hits < q.Limit && time.Now().Before(deadline); i++ {
		if ctx.Err() != nil {
			return llmkit.ToolResult{}, ctx.Err()
		}
		b := books[i]
		if len([]rune(out.String())) > 10800 {
			break
		}
		if t.progress != nil {
			t.progress(llmkit.ToolStreamProgress{Phase: llmkit.ToolStreamReading, ToolName: "search_library", Calls: i + 1, MaxCalls: len(books)})
		}
		limit := min(3, q.Limit-hits)
		raw, _ := json.Marshal(map[string]any{"query": q.Query, "hitLimit": limit})
		r, err := t.fetchChecked(ctx, b.ID, "search_pdf", raw, deadline)
		if err != nil {
			failed++
			fmt.Fprintf(&out, "%s %s\n", b.ID, err)
			continue
		}
		if len(r.Sources) == 0 && r.NextPage == 0 && r.Notice == "" {
			continue
		}
		out.WriteString(t.q.shelf.label(b.ID))
		fmt.Fprintf(&out, "[%s] %s\n", b.ID, cleanShelf(b.Info.Title, 120))
		if len(r.Sources) > 0 {
			matched++
		}
		truncated := false
		for _, src := range r.Sources {
			src.Text = cleanShelf(src.Text, 200)
			if len([]rune(out.String()+src.Text)) > 11400 || !llmkit.ToolTextFits(ctx, out.String()+src.Text+" nextOffset=00000", false) {
				truncated = true
				fmt.Fprintln(&out, "上下文受限，请单书续查")
				break
			}
			src.ID = fmt.Sprintf("S%d", len(t.sources)+1)
			src.DocumentID = r.Fingerprint
			src.SourceType = "search"
			src.BookTitle = b.Info.Title
			src.ShelfID, src.ShelfName, src.BookID = t.q.shelf.source(b.ID)
			t.sources = append(t.sources, src)
			hits++
			fmt.Fprintf(&out, "[%s] p.%d %s\n", src.ID, src.Page, src.Text)
		}
		if truncated || r.NextPage > 0 || r.Notice != "" {
			partial++
		}
		if r.NextPage > 0 || r.Notice != "" {
			fmt.Fprintf(&out, "partial %s startPage=%d offset=%d\n", r.Notice, r.NextPage, r.NextOffset)
		}
	}
	header := fmt.Sprintf("候选 %d，本批尝试 %d，命中 %d，未查完 %d，失败 %d，剩余 %d", len(books), i-start, matched, partial, failed, len(books)-i)
	if i < len(books) {
		header += fmt.Sprintf(" nextOffset=%d", i)
	}
	return llmkit.ToolResult{Text: header + "\n" + out.String()}, nil
}
