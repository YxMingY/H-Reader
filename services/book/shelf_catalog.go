package book

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/text/unicode/norm"
)

// Catalog is a per-question snapshot. Paths stay behind the desktop bridge.
type Catalog struct {
	Fetch                            func(string) (string, error)
	Library, Kind, Current, Revision string
	Missing                          int
	Folders                          map[string]*ShelfNode
	Books                            map[string]*ShelfItem
	Ordered                          []*ShelfItem
	Warning                          bool
	root                             string
}
type ShelfNode struct {
	ID, Name, Parent string
	Count            int
}
type ShelfItem struct {
	Info             BookInfo
	ID, Author, Year string
	Groups           []string
	relative         string
}

func FoldShelf(s string) string { return strings.ToLower(norm.NFC.String(s)) }
func shelfID(prefix, library, key string) string {
	sum := sha256.Sum256([]byte(library + "\x00" + key))
	return fmt.Sprintf("%s%x", prefix, sum[:6])
}

func (a *BookService) chatZoteroSnapshot(root string) (ZoteroLibrary, error) {
	a.editor.Lock()
	defer a.editor.Unlock()
	if a.chatZotero != nil && a.chatZoteroRoot == root {
		return *a.chatZotero, nil
	}
	return readZoteroSQLite(root)
}

func Snapshot(a *BookService, library, folder string) (*Catalog, error) {
	list, err := a.GetLibraryList()
	if err != nil {
		return nil, err
	}
	for _, lib := range list.Entries {
		if lib.ID != library {
			continue
		}
		c := &Catalog{Library: library, Kind: lib.Kind, root: lib.Path, Folders: map[string]*ShelfNode{}, Books: map[string]*ShelfItem{}}
		switch lib.Kind {
		case folderSource:
			listing, err := a.ScanShelf(lib.Path)
			if err != nil {
				return nil, err
			}
			for _, d := range listing.Directories {
				parent := filepath.ToSlash(filepath.Dir(filepath.FromSlash(d.Path)))
				if parent == "." {
					parent = ""
				}
				c.addFolder("f", d.Path, filepath.Base(d.Path), parent, folder)
			}
			for _, b := range listing.Books {
				rel, err := filepath.Rel(lib.Path, b.Path)
				if err != nil {
					continue
				}
				group := filepath.ToSlash(filepath.Dir(rel))
				item := &ShelfItem{Info: b}
				if group != "." {
					item.Groups = []string{shelfID("f", library, group)}
				}
				c.addBook(item, filepath.ToSlash(rel))
			}
		case zoteroSource:
			z, err := a.chatZoteroSnapshot(lib.Path)
			if err != nil {
				return nil, err
			}
			c.Missing = z.Missing
			c.addFolder("c", "zotero:unfiled", "未归类", "", folder)
			for _, g := range z.Collections {
				parent := ""
				if g.ParentID != 0 {
					parent = strconv.FormatInt(g.ParentID, 10)
				}
				c.addFolder("c", strconv.FormatInt(g.ID, 10), g.Name, parent, folder)
			}
			for _, p := range z.PDFs {
				item := &ShelfItem{Info: p.Book, Author: p.Author, Year: p.Year}
				if item.Info.Version == "" {
					item.Info.Version = currentVersion(item.Info.Path)
				}
				for _, id := range p.CollectionIDs {
					group := shelfID("c", library, strconv.FormatInt(id, 10))
					if c.Folders[group] != nil {
						item.Groups = append(item.Groups, group)
					}
				}
				if len(item.Groups) == 0 {
					item.Groups = []string{shelfID("c", library, "zotero:unfiled")}
				}
				c.addBook(item, p.Key)
			}
		default:
			return nil, errors.New("库类型不可用")
		}
		c.finish()
		if folder != "" && c.Current == "" {
			return nil, errors.New("当前位置已失效，请刷新书架")
		}
		return c, nil
	}
	return nil, errors.New("书库不可用")
}

func (c *Catalog) addFolder(prefix, key, name, parent, current string) {
	id := shelfID(prefix, c.Library, key)
	if parent != "" {
		parent = shelfID(prefix, c.Library, parent)
	}
	c.Folders[id] = &ShelfNode{ID: id, Name: name, Parent: parent}
	if key == current {
		c.Current = id
	}
}
func (c *Catalog) addBook(b *ShelfItem, key string) {
	rel, err := filepath.Rel(c.root, b.Info.Path)
	if err != nil || !filepath.IsLocal(rel) || !strings.EqualFold(filepath.Ext(rel), ".pdf") {
		return
	}
	st, err := os.Lstat(b.Info.Path)
	if err != nil || !st.Mode().IsRegular() {
		c.Missing++
		return
	}
	b.relative = rel
	b.ID = shelfID("b", c.Library, key+"\x00"+b.Info.Version)
	c.Books[b.ID] = b
}
func (c *Catalog) finish() {
	var keys []string
	for id, g := range c.Folders {
		seen := map[string]bool{id: true}
		for p := g.Parent; p != ""; p = c.Folders[p].Parent {
			if seen[p] || c.Folders[p] == nil {
				g.Parent = ""
				c.Warning = true
				break
			}
			seen[p] = true
		}
		keys = append(keys, id+g.Name+g.Parent)
	}
	for _, b := range c.Books {
		seen := map[string]bool{}
		for _, id := range b.Groups {
			for id != "" && !seen[id] && c.Folders[id] != nil {
				seen[id] = true
				c.Folders[id].Count++
				id = c.Folders[id].Parent
			}
		}
		c.Ordered = append(c.Ordered, b)
		keys = append(keys, b.ID+b.Info.Title+strings.Join(b.Groups, ","))
	}
	sort.Strings(keys)
	c.Revision = shelfID("v", c.Library, strings.Join(keys, "\x00"))
	sort.Slice(c.Ordered, func(i, j int) bool {
		a, b := c.Ordered[i], c.Ordered[j]
		x, y := FoldShelf(a.Info.Title), FoldShelf(b.Info.Title)
		if x == y {
			return a.ID < b.ID
		}
		return x < y
	})
}

// OpenRoot confines resolution even if a directory changes after discovery.
func (c *Catalog) open(id string) (*os.File, error) {
	b := c.Books[id]
	denied := errors.New("UNAVAILABLE")
	if b == nil {
		return nil, denied
	}
	root, err := os.OpenRoot(c.root)
	if err != nil {
		return nil, denied
	}
	defer root.Close()
	f, err := root.Open(b.relative)
	if err != nil {
		return nil, denied
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || fileVersion(st) != b.Info.Version {
		f.Close()
		return nil, denied
	}
	return f, nil
}

func (c *Catalog) Validate(id string) error {
	f, err := c.open(id)
	if err != nil {
		return err
	}
	return f.Close()
}

func (c *Catalog) Read(id string) ([]byte, error) {
	if c.Fetch != nil && c.Books[id] != nil {
		path, err := c.Fetch(c.Books[id].Info.ID)
		if err != nil {
			return nil, err
		}
		return os.ReadFile(path)
	}
	f, err := c.open(id)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, errors.New("UNAVAILABLE")
	}
	return data, nil
}

// RemoteCatalog builds the same short IDs from a verified peer manifest.
// Info.ID is an opaque download token, never a path.
func RemoteCatalog(library, folder string, items []ZoteroPDF, collections []ZoteroCollection, zotero bool) *Catalog {
	c := &Catalog{Library: library, Kind: "folder", Books: map[string]*ShelfItem{}, Folders: map[string]*ShelfNode{}}
	if zotero {
		c.Kind = "zotero"
		c.addFolder("c", "zotero:unfiled", "未归类", "", folder)
		for _, g := range collections {
			parent := ""
			if g.ParentID != 0 {
				parent = strconv.FormatInt(g.ParentID, 10)
			}
			c.addFolder("c", strconv.FormatInt(g.ID, 10), g.Name, parent, folder)
		}
	}
	for _, item := range items {
		b := &ShelfItem{Info: item.Book, Author: item.Author, Year: item.Year}
		b.Info.Path = filepath.Base(item.Filename)
		key := item.Key
		if zotero {
			for _, n := range item.CollectionIDs {
				g := shelfID("c", library, strconv.FormatInt(n, 10))
				if c.Folders[g] != nil {
					b.Groups = append(b.Groups, g)
				}
			}
			if len(b.Groups) == 0 {
				b.Groups = []string{shelfID("c", library, "zotero:unfiled")}
			}
		} else {
			key = filepath.ToSlash(item.Filename)
			parent := ""
			parts := strings.Split(key, "/")
			for _, part := range parts[:len(parts)-1] {
				path := part
				if parent != "" {
					path = parent + "/" + part
				}
				c.addFolder("f", path, part, parent, folder)
				parent = path
			}
			if parent != "" {
				b.Groups = []string{shelfID("f", library, parent)}
			}
		}
		b.ID = shelfID("b", library, key+"\x00"+b.Info.Version)
		c.Books[b.ID] = b
	}
	c.finish()
	return c
}
