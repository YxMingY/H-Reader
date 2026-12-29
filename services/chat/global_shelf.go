package chat

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"hreader/services/book"
	"hreader/services/config"
)

type LibrarySource struct {
	Key, Name, Device string
}

type globalBook struct {
	source  LibrarySource
	catalog *book.Catalog
	native  string
}

type globalShelf struct {
	books      map[string]globalBook
	roots      []*book.ShelfNode
	remoteKeys []string
	failed     int
}

func globalID(prefix, key, id string) string {
	sum := sha256.Sum256([]byte(key + "\x00" + id))
	return fmt.Sprintf("%s%x", prefix, sum[:10])
}

func (c *ChatService) globalCatalog(ctx context.Context, s *shelfRequest) (*book.Catalog, error) {
	prefs, err := config.ShelfPreferences()
	if err != nil || prefs["shelfAI/global"] != "true" || prefs["hreader.pdfReadingMode"] == "disabled" || s.vision && prefs["hreader.pdfReadingMode"] != "images" {
		return nil, errors.New("请先允许全局查阅")
	}
	list, err := c.Books.GetLibraryList()
	if err != nil {
		return nil, err
	}
	var sources []LibrarySource
	for _, entry := range list.Entries {
		sources = append(sources, LibrarySource{Key: entry.ID, Name: entry.Name})
	}
	g := &globalShelf{books: map[string]globalBook{}}
	if c.Remote != nil && c.Remote.Sources != nil {
		remote, failed := c.Remote.Sources(ctx)
		sources = append(sources, remote...)
		g.failed = failed
	}
	sort.Slice(sources, func(i, j int) bool { return sources[i].Key < sources[j].Key })
	merged := &book.Catalog{Kind: "global", Folders: map[string]*book.ShelfNode{}, Books: map[string]*book.ShelfItem{}}
	revision := sha256.New()
	var queues [][]*book.ShelfItem
	for _, src := range sources {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if prefs["shelfAI/"+src.Key] == "false" {
			continue
		}
		cat, err := c.catalog(ctx, src.Key, "")
		if err != nil {
			g.failed++
			continue
		}
		if strings.Contains(src.Key, "/") {
			g.remoteKeys = append(g.remoteKeys, src.Key)
		}
		if src.Device != "" {
			src.Name = src.Device + " / " + src.Name
		}
		src.Name = cleanShelf(src.Name, 180)
		fmt.Fprintf(revision, "%q %q %q\n", src.Key, src.Name, cat.Revision)
		queue := g.addLibrary(merged, src, cat)
		if len(queue) > 0 {
			queues = append(queues, queue)
		}
	}
	// Interleave libraries so a large library cannot monopolize the first batch.
	for len(queues) > 0 {
		next := queues[:0]
		for _, queue := range queues {
			merged.Ordered = append(merged.Ordered, queue[0])
			if len(queue) > 1 {
				next = append(next, queue[1:])
			}
		}
		queues = next
	}
	merged.Revision = fmt.Sprintf("global-%x", revision.Sum(nil))
	s.global = g
	return merged, nil
}

func (g *globalShelf) list(q shelfQuery) string {
	var rows []string
	for _, root := range g.roots {
		if strings.Contains(book.FoldShelf(root.Name), q.Query) {
			rows = append(rows, fmt.Sprintf("[%s] %s · %d 份 PDF\n", root.ID, root.Name, root.Count))
		}
	}
	out := fmt.Sprintf("匹配 %d 个书库。\n", len(rows))
	for i := q.Offset; i < len(rows); i++ {
		if i-q.Offset >= q.Limit || len([]rune(out+rows[i])) > 11800 {
			return out + fmt.Sprintf("nextOffset=%d", i)
		}
		out += rows[i]
	}
	return out
}

func (s *shelfRequest) source(id string) (key, name, native string) {
	if s.global == nil {
		return s.library, "", id
	}
	b := s.global.books[id]
	return b.source.Key, b.source.Name, b.native
}

func (s *shelfRequest) label(id string) string {
	if s.global == nil {
		return ""
	}
	b := s.global.books[id]
	return fmt.Sprintf("[%s] %s / ", globalID("l", b.source.Key, ""), b.source.Name)
}

func (s *shelfRequest) read(id string) ([]byte, error) {
	if s.global == nil {
		return s.catalog.Read(id)
	}
	b, ok := s.global.books[id]
	if !ok {
		return nil, errors.New("DENIED")
	}
	return b.catalog.Read(b.native)
}

// Cached PDF.js documents must pass the same live checks as fresh downloads.
func (t *shelfTurn) authorized(ctx context.Context, key string) bool {
	if peer, lib, remote := strings.Cut(key, "/"); remote {
		bridge := t.service.Remote
		return bridge != nil && bridge.Allowed != nil && bridge.Allowed(ctx, peer, lib)
	}
	return true
}

func (t *shelfTurn) fetchChecked(ctx context.Context, id, name string, args json.RawMessage, deadline time.Time) (PDFToolResult, error) {
	key, _, _ := t.q.shelf.source(id)
	if !t.authorized(ctx, key) {
		return PDFToolResult{}, errors.New("DENIED")
	}
	result, err := t.fetch(ctx, id, name, args, deadline)
	if err == nil && !t.authorized(ctx, key) {
		return PDFToolResult{}, errors.New("DENIED")
	}
	return result, err
}

// Give each source its own ID namespace, even when two peers share a library UUID.
// Only the original catalog may open the underlying document.
func (g *globalShelf) addLibrary(merged *book.Catalog, src LibrarySource, cat *book.Catalog) []*book.ShelfItem {
	root := globalID("l", src.Key, "")
	node := &book.ShelfNode{ID: root, Name: src.Name, Count: len(cat.Books)}
	merged.Folders[root] = node
	label := *node
	location := "本机"
	if strings.Contains(src.Key, "/") {
		location = "远程"
	}
	label.Name += fmt.Sprintf(" · %s · %s · %d 个目录或分类", location, cat.Kind, len(cat.Folders))
	g.roots = append(g.roots, &label)
	merged.Missing += cat.Missing
	merged.Warning = merged.Warning || cat.Warning
	group := func(id string) string {
		if id == "" {
			return root
		}
		return globalID(id[:1], src.Key, id)
	}
	for _, folder := range cat.Folders {
		clone := *folder
		clone.ID, clone.Parent = group(folder.ID), group(folder.Parent)
		merged.Folders[clone.ID] = &clone
	}
	var queue []*book.ShelfItem
	for _, item := range cat.Ordered {
		clone := *item
		clone.ID = globalID("b", src.Key, item.ID)
		clone.Groups = nil
		for _, id := range item.Groups {
			clone.Groups = append(clone.Groups, group(id))
		}
		if len(clone.Groups) == 0 {
			clone.Groups = []string{root}
		}
		merged.Books[clone.ID] = &clone
		g.books[clone.ID] = globalBook{src, cat, item.ID}
		queue = append(queue, &clone)
	}
	return queue
}
