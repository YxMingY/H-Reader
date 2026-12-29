package chat

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode"

	"hreader/services/book"
)

type shelfQuery struct {
	Scope                []string
	View, Query, Field   string
	Depth, Offset, Limit int
}

func cleanShelf(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
func parseShelf(name string, raw []byte) (shelfQuery, error) {
	q := shelfQuery{Limit: 20}
	invalid := errors.New("INVALID_ARGUMENT")
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return q, invalid
	}
	allowed := []string{"scope", "offset", "limit"}
	if name == "list_libraries" {
		allowed = []string{"query", "offset", "limit"}
	} else if name == "list_books" {
		allowed = append(allowed, "view", "depth")
		q.View = "folders"
		q.Depth = 2
		q.Limit = 50
	} else {
		allowed = append(allowed, "query")
		if name == "search_books" {
			allowed = append(allowed, "field")
			q.Field = "all"
		}
	}
	for k, v := range fields {
		if !slices.Contains(allowed, k) || bytes.Equal(v, []byte("null")) {
			return q, invalid
		}
	}
	if json.Unmarshal(raw, &q) != nil || q.Offset < 0 || q.Limit < 1 || q.Limit > 100 || len(q.Scope) > 100 || q.Scope != nil && len(q.Scope) == 0 {
		return q, invalid
	}
	q.Query = book.FoldShelf(strings.TrimSpace(q.Query))
	if name == "list_libraries" {
		if len([]rune(q.Query)) > 200 {
			return q, invalid
		}
		return q, nil
	} else if name == "list_books" {
		if !slices.Contains([]string{"folders", "books", "tree"}, q.View) || q.Depth < 1 || q.Depth > 20 || q.View == "books" && fields["depth"] != nil {
			return q, invalid
		}
	} else if q.Query == "" || len([]rune(q.Query)) > 200 || name == "search_library" && q.Limit > 50 || name == "search_books" && !slices.Contains([]string{"all", "title", "folder", "author", "filename", "year"}, q.Field) {
		return q, invalid
	}
	return q, nil
}
func groupPath(c *book.Catalog, id string) string {
	var parts []string
	for g := c.Folders[id]; g != nil; g = c.Folders[g.Parent] {
		parts = append(parts, g.Name)
	}
	slices.Reverse(parts)
	return strings.Join(parts, "/")
}
func (q shelfQuery) selectBooks(c *book.Catalog) ([]*book.ShelfItem, error) {
	for _, id := range q.Scope {
		if c.Folders[id] == nil && (c.Books[id] == nil || q.View == "folders") {
			return nil, errors.New("INVALID_SCOPE")
		}
	}
	var result []*book.ShelfItem
	ranks := map[string]int{}
	for _, b := range c.Ordered {
		match := q.Scope == nil || slices.Contains(q.Scope, b.ID)
		fields := map[string]string{"title": b.Info.Title, "filename": filepath.Base(b.Info.Path), "author": b.Author, "year": b.Year}
		for _, id := range b.Groups {
			fields["folder"] += groupPath(c, id) + "\n"
			for g := c.Folders[id]; g != nil; g = c.Folders[g.Parent] {
				if slices.Contains(q.Scope, g.ID) {
					match = true
				}
			}
		}
		if !match {
			continue
		}
		if q.Field != "" {
			rank := 4
			for k, v := range fields {
				v = book.FoldShelf(v)
				if (q.Field != "all" && q.Field != k) || !strings.Contains(v, q.Query) {
					continue
				}
				r := 3
				if k == "title" {
					r = 2
					if strings.HasPrefix(v, q.Query) {
						r = 1
					}
					if v == q.Query {
						r = 0
					}
				}
				rank = min(rank, r)
			}
			if rank == 4 {
				continue
			}
			ranks[b.ID] = rank
		}
		result = append(result, b)
	}
	sort.SliceStable(result, func(i, j int) bool { return ranks[result[i].ID] < ranks[result[j].ID] })
	return result, nil
}

func shelfList(c *book.Catalog, q shelfQuery, books []*book.ShelfItem) string {
	type row struct{ group, text string }
	var rows []row
	groups := map[string][]*book.ShelfItem{}
	for _, b := range books {
		if len(b.Groups) == 0 {
			groups[""] = append(groups[""], b)
		}
		for _, g := range b.Groups {
			groups[g] = append(groups[g], b)
		}
	}
	label := func(b *book.ShelfItem) string {
		return b.ID + " " + cleanShelf(strings.TrimSpace(b.Info.Title+" "+b.Author+" "+b.Year), 300)
	}
	if q.View == "" || q.View == "books" {
		for _, b := range books {
			group := "根目录"
			line := label(b)
			if len(b.Groups) > 0 {
				group = "[" + b.Groups[0] + "] " + cleanShelf(groupPath(c, b.Groups[0]), 400)
				if len(b.Groups) > 1 {
					line += " (" + cleanShelf(strings.Join(b.Groups[1:], ","), 200) + ")"
				}
			}
			rows = append(rows, row{group, line})
		}
		if q.View == "books" {
			sort.SliceStable(rows, func(i, j int) bool { return rows[i].group < rows[j].group })
		}
	} else {
		children := map[string][]*book.ShelfNode{}
		for _, g := range c.Folders {
			children[g.Parent] = append(children[g.Parent], g)
		}
		for _, list := range children {
			sort.Slice(list, func(i, j int) bool {
				a, b := list[i], list[j]
				return book.FoldShelf(a.Name)+a.ID < book.FoldShelf(b.Name)+b.ID
			})
		}
		shown := map[string]bool{}
		var walk func(string, int)
		walk = func(id string, depth int) {
			prefix := strings.Repeat("  ", depth)
			heading := "根目录"
			if id != "" {
				heading = "[" + id + "] " + cleanShelf(groupPath(c, id), 400)
			}
			if q.View == "tree" {
				for _, b := range groups[id] {
					rows = append(rows, row{heading, prefix + label(b)})
					shown[b.ID] = true
				}
			}
			if depth == q.Depth {
				return
			}
			for _, g := range children[id] {
				suffix := ""
				if depth+1 == q.Depth && len(children[g.ID]) > 0 {
					suffix = " …"
				}
				rows = append(rows, row{heading, fmt.Sprintf("%s[%s] %s (%d)%s", prefix, g.ID, cleanShelf(g.Name, 200), g.Count, suffix)})
				walk(g.ID, depth+1)
			}
		}
		if q.Scope == nil {
			if c.Kind == "global" {
				for _, root := range children[""] {
					rows = append(rows, row{"书库", fmt.Sprintf("[%s] %s (%d)", root.ID, cleanShelf(root.Name, 180), root.Count)})
					walk(root.ID, 0)
				}
			} else {
				walk("", 0)
			}
		} else {
			roots := map[string]bool{}
			for _, id := range q.Scope {
				if g := c.Folders[id]; g != nil && !roots[id] {
					roots[id] = true
					nested := false
					for p := g.Parent; p != ""; p = c.Folders[p].Parent {
						if slices.Contains(q.Scope, p) {
							nested = true
							break
						}
					}
					if !nested {
						walk(id, 0)
					}
				}
			}
			for _, b := range books {
				if !shown[b.ID] && slices.Contains(q.Scope, b.ID) {
					rows = append(rows, row{"指定图书", label(b)})
				}
			}
		}
	}
	out := fmt.Sprintf("范围内 %d 份 PDF，%d 条记录，根层直属 %d 份。用 view=books 查看书目。\n", len(books), len(rows), len(groups[""]))
	if c.Warning {
		out += "分类层级异常，已将异常节点置于根层。\n"
	}
	last := ""
	for i := q.Offset; i < len(rows); i++ {
		r := rows[i]
		line := r.text + "\n"
		if r.group != last && (q.View == "" || q.View == "books" || i == q.Offset || len(q.Scope) > 1) {
			line = r.group + "\n" + line
		}
		if i-q.Offset >= q.Limit || len([]rune(out+line)) > 11940 {
			out += fmt.Sprintf("nextOffset=%d", i)
			break
		}
		out += line
		last = r.group
	}
	return out
}
