// Package remotelibrary serves read-only snapshots on paired device channels.
package remotelibrary

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"hreader/services/book"
	"hreader/services/config"
	"hreader/services/network"
)

const block = 512 << 10

var denied = errors.New("书库未共享或已移除")
var stale = errors.New("远程文件不可用或已变化，请刷新书库")

type Source struct{ ID, Name, Kind, Proof, Chats string }
type File struct {
	ID, Relative, Version string
	Size                  int64
	PDF                   book.ZoteroPDF
}
type Catalog struct {
	Files       []File
	Collections []book.ZoteroCollection
	Revision    string
}
type Request struct {
	Library, ID, Revision string
	Offset                int64
	Key, Owner            string `json:"-"`
}
type location struct {
	rel  string
	file File
}
type Server struct {
	Books *book.BookService
	mu    sync.RWMutex
	index map[string]map[string]location
}

func hash(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

func scan(ctx context.Context, e config.LibraryEntry) (Catalog, map[string]location, error) {
	var out Catalog
	index := make(map[string]location)
	add := func(rel string, info os.FileInfo, p book.ZoteroPDF) {
		if !info.Mode().IsRegular() || !strings.EqualFold(filepath.Ext(rel), ".pdf") || info.Size() < 5 {
			return
		}
		v := fmt.Sprintf("%d-%d", info.Size(), info.ModTime().UnixNano())
		id := hash(e.ID + "\x00" + rel + "\x00" + v)
		p.Book.ID, p.Book.Path, p.Book.Version = id, "", v
		f := File{ID: id, Version: v, Size: info.Size(), PDF: p, Relative: filepath.ToSlash(rel)}
		if e.Kind == "zotero" {
			f.Relative = p.Filename
		}
		index[id] = location{rel, f}
		out.Files = append(out.Files, f)
	}
	if e.Kind == "zotero" {
		lib, err := book.SharedZotero(e.Path)
		if err != nil || lib.LocalAPISetup != "" {
			return out, nil, stale
		}
		out.Collections = lib.Collections
		for _, p := range lib.PDFs {
			rel, err := filepath.Rel(e.Path, p.Book.Path)
			if err != nil || !filepath.IsLocal(rel) {
				continue
			}
			if info, err := os.Lstat(p.Book.Path); err == nil {
				add(rel, info, p)
			}
		}
	} else {
		if _, err := book.DownloadFolder(e.Path); err != nil {
			return out, nil, denied
		}
		err := filepath.WalkDir(e.Path, func(path string, d os.DirEntry, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				if path == e.Path {
					return stale
				}
				return nil
			}
			if d.IsDir() {
				if _, err := os.Lstat(filepath.Join(path, "zotero.sqlite")); !os.IsNotExist(err) {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.EqualFold(filepath.Ext(path), ".pdf") {
				return nil
			}
			rel, err := filepath.Rel(e.Path, path)
			if err != nil || !filepath.IsLocal(rel) {
				return nil
			}
			if info, err := d.Info(); err == nil {
				add(rel, info, book.ZoteroPDF{Book: book.BookInfo{Title: strings.TrimSuffix(d.Name(), filepath.Ext(d.Name()))}, Filename: d.Name()})
			}
			return nil
		})
		if err != nil {
			return out, nil, stale
		}
	}
	data, _ := json.Marshal(out)
	out.Revision = hash(string(data))
	return out, index, nil
}

// Every request, including resumed blocks, resolves the grant and library
// again. The caller never supplies a path.
func (s *Server) Handle(ctx context.Context, method string, data json.RawMessage) (any, error) {
	c := network.ChannelFromContext(ctx)
	var r Request
	if !c.SupportsLibraries() || json.Unmarshal(data, &r) != nil {
		return nil, denied
	}
	settings, err := s.Books.GetLibraryList()
	if err != nil {
		return nil, denied
	}
	var sources []Source
	for _, e := range settings.Entries {
		if !c.Shares(e.ID) || (e.Kind != "folder" && e.Kind != "zotero") {
			continue
		}
		if method == "library.list" {
			src := Source{ID: e.ID, Name: e.Name, Kind: e.Kind, Chats: c.ChatMode(e.ID)}
			if e.Kind == "zotero" {
				src.Proof = book.AccountProof(e.Path, c.KeyDigestSecret())
			}
			sources = append(sources, src)
		} else if e.ID == r.Library {
			result, err := s.serve(ctx, e, r, method)
			if !c.Shares(e.ID) {
				return nil, denied
			}
			return result, err
		}
	}
	if method == "library.list" {
		return sources, nil
	}
	return nil, denied
}

func (s *Server) serve(ctx context.Context, e config.LibraryEntry, r Request, method string) (any, error) {
	key := e.ID + "\x00" + e.Path
	if method == "library.catalog" {
		catalog, index, err := scan(ctx, e)
		if err != nil {
			return nil, err
		}
		s.mu.Lock()
		if s.index == nil {
			s.index = make(map[string]map[string]location)
		}
		s.index[key] = index
		s.mu.Unlock()
		if r.Revision == catalog.Revision {
			return Catalog{Revision: r.Revision}, nil
		}
		return catalog, nil
	}
	s.mu.RLock()
	loc, ok := s.index[key][r.ID]
	s.mu.RUnlock()
	if !ok {
		return nil, stale
	}
	root, err := os.OpenRoot(e.Path)
	if err != nil {
		return nil, stale
	}
	defer root.Close()
	f, err := root.Open(loc.rel)
	if err != nil {
		return nil, stale
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || fmt.Sprintf("%d-%d", info.Size(), info.ModTime().UnixNano()) != loc.file.Version {
		return nil, stale
	}
	var header [1024]byte
	n, _ := f.ReadAt(header[:], 0)
	if !bytes.Contains(header[:n], []byte("%PDF-")) {
		return nil, stale
	}
	switch method {
	case "library.info":
		h := sha256.New()
		if _, err = io.Copy(h, f); err != nil {
			return nil, stale
		}
		return Metadata{Key: loc.file.PDF.Key, Owner: loc.file.PDF.Owner, Size: info.Size(), Digest: fmt.Sprintf("%x", h.Sum(nil))}, nil
	case "library.block":
		if r.Offset < 0 || r.Offset >= info.Size() {
			return nil, stale
		}
		buf := make([]byte, min(int64(block), info.Size()-r.Offset))
		if _, err = f.ReadAt(buf, r.Offset); err != nil {
			return nil, stale
		}
		return buf, nil
	case "library.cover":
		// Native rendering is path based, so reject symlinks in all components.
		base, err := filepath.EvalSymlinks(e.Path)
		if err != nil {
			return nil, stale
		}
		path := filepath.Join(base, loc.rel)
		if actual, err := filepath.EvalSymlinks(path); err != nil || actual != path {
			return nil, stale
		}
		cover, err := s.Books.ShelfCover(ctx, path, loc.file.Version)
		if err != nil {
			return nil, stale
		}
		return cover, nil
	}
	return nil, denied
}
