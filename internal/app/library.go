package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"hreader/services/book"
	"hreader/services/network"
	"hreader/services/remotelibrary"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func (s *NetworkService) handle(ctx context.Context, secret []byte, method string, data json.RawMessage) (any, error) {
	if method == "library.chat" {
		return s.serveChat(ctx, data)
	}
	if strings.HasPrefix(method, "library.") {
		return s.shelf.Handle(ctx, method, data)
	}
	return s.sync.Handle(ctx, secret, method, data)
}

func (s *NetworkService) ShareLibrary(peer, id string, enable bool) error {
	if s.err != nil {
		return s.err
	}
	if enable {
		l, err := s.shelf.Books.GetLibraryList()
		if err != nil {
			return err
		}
		for _, e := range l.Entries {
			if e.ID == id && (e.Kind == "folder" || e.Kind == "zotero") {
				if e.Kind == "folder" {
					if _, err := book.DownloadFolder(e.Path); err != nil {
						return err
					}
				}
				return s.manager.ShareLibrary(peer, id, true)
			}
		}
		return errors.New("没有找到书库")
	}
	return s.manager.ShareLibrary(peer, id, false)
}

func (s *NetworkService) libraryChannel(id string) (*network.Channel, error) {
	if s.err != nil {
		return nil, s.err
	}
	ch, err := s.manager.PreviewChannel(id)
	if err != nil {
		return nil, err
	}
	if !ch.SupportsLibraries() {
		return nil, errors.New("对方版本不支持共享书库")
	}
	return ch, nil
}

type remoteSource struct{ ID, Name, Kind, Local, Chats string }

func (s *NetworkService) sources(ctx context.Context, ch *network.Channel) ([]remoteSource, error) {
	var list []remotelibrary.Source
	if err := ch.Call(ctx, "library.list", remotelibrary.Request{}, &list); err != nil {
		return nil, err
	}
	l, err := s.shelf.Books.GetLibraryList()
	if err != nil {
		return nil, err
	}
	local := map[string]string{}
	for _, e := range l.Entries {
		if e.Kind == "zotero" {
			local[book.AccountProof(e.Path, ch.KeyDigestSecret())] = e.ID
		}
	}
	var out []remoteSource
	for _, x := range list {
		src := remoteSource{ID: x.ID, Name: x.Name, Kind: x.Kind, Chats: x.Chats}
		if x.Kind == "zotero" && x.Proof != "" {
			src.Local = local[x.Proof]
		}
		out = append(out, src)
	}
	return out, nil
}
func (s *NetworkService) RemoteLibraries(ctx context.Context, peer string) (string, error) {
	ch, err := s.libraryChannel(peer)
	if err != nil {
		return "", err
	}
	list, err := s.sources(ctx, ch)
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(list)
	return string(data), err
}
func (s *NetworkService) RemoteCatalog(ctx context.Context, peer, library, revision string) (string, error) {
	ch, err := s.libraryChannel(peer)
	if err != nil {
		return "", err
	}
	var out remotelibrary.Catalog
	if err = ch.Call(ctx, "library.catalog", remotelibrary.Request{Library: library, Revision: revision}, &out); err != nil {
		return "", err
	}
	data, err := json.Marshal(out)
	return string(data), err
}
func (s *NetworkService) RemoteCover(ctx context.Context, peer, library, id string) (string, error) {
	ch, err := s.libraryChannel(peer)
	if err != nil {
		return "", err
	}
	var jpeg string
	err = ch.Call(ctx, "library.cover", remotelibrary.Request{Library: library, ID: id}, &jpeg)
	return jpeg, err
}

func (s *NetworkService) RemotePDF(ctx context.Context, peer, library, id, dir, relative string) (string, error) {
	ch, err := s.libraryChannel(peer)
	if err != nil {
		return "", err
	}
	path, err := s.downloads.Fetch(ctx, ch, remotelibrary.Request{Library: library, ID: id}, func(n, total int64) {
		if app := application.Get(); app != nil {
			_ = app.Event.Emit("library:progress", id, n, total)
		}
	})
	if err != nil || dir == "" {
		return path, err
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	return remotelibrary.Save(path, dir, relative)
}

// Only the receiving desktop can request a local write. This method is never
// dispatched through the peer RPC handler.
func (s *NetworkService) RestoreRemotePDF(ctx context.Context, peer, library, id, local, key, owner, filename string, version int64) error {
	ch, err := s.libraryChannel(peer)
	if err != nil {
		return err
	}
	list, err := s.sources(ctx, ch)
	if err != nil {
		return err
	}
	for _, src := range list {
		if local != "" && src.ID == library && src.Local == local {
			path, err := s.downloads.Fetch(ctx, ch, remotelibrary.Request{Library: library, ID: id, Key: key, Owner: owner}, nil)
			if err != nil {
				return err
			}
			if err = ctx.Err(); err != nil {
				return err
			}
			return book.RestoreMissing(s.shelf.Books, local, book.ZoteroChange{Key: key, Source: owner, Version: version}, path, filename)
		}
	}
	return errors.New("未确认同一 Zotero 账号")
}

func (s *NetworkService) RemoteCache(clear bool, keep string) (int64, error) {
	return s.downloads.Cache(clear, keep)
}
