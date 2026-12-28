package app

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/wailsapp/wails/v3/pkg/application"
	"hreader/services/book"
	"hreader/services/chat"
	"hreader/services/network"
	"hreader/services/remotelibrary"
	"time"
)

var chatDenied = errors.New("对方未授权该书库会话操作，或书库已离线")

func (s *NetworkService) ShareChats(peer, id, mode string) error {
	if s.err != nil {
		return s.err
	}
	return s.manager.ShareChats(peer, id, mode)
}
func (s *NetworkService) serveChat(ctx context.Context, data json.RawMessage) (any, error) {
	ch := network.ChannelFromContext(ctx)
	var r chat.RemoteRequest
	if json.Unmarshal(data, &r) != nil || ch == nil || s.chats == nil {
		return nil, chatDenied
	}
	allowed := func() bool {
		mode := ch.ChatMode(r.Library)
		return ctx.Err() == nil && (mode == "write" || mode == "read" && (r.Action == "list" || r.Action == "load"))
	}
	if !allowed() {
		return nil, chatDenied
	}
	list, err := s.shelf.Books.GetLibraryList()
	if err != nil {
		return nil, chatDenied
	}
	for _, entry := range list.Entries {
		if entry.ID == r.Library && allowed() {
			result, err := chat.ServeRemote(ctx, s.chats, r, allowed)
			if !allowed() {
				return nil, chatDenied
			}
			if err != nil {
				return nil, errors.New("远程会话操作失败，请刷新后重试")
			}
			if r.Action == "append" || r.Action == "rename" || r.Action == "create" {
				if app := application.Get(); app != nil {
					app.Event.Emit("library:chat-updated", r.Library)
				}
			}
			return result, nil
		}
	}
	return nil, chatDenied
}
func (s *NetworkService) chatCall(ctx context.Context, peer string, r chat.RemoteRequest, out any) error {
	ch, err := s.libraryChannel(peer)
	if err != nil {
		return err
	}
	return ch.Call(ctx, "library.chat", r, out)
}
func (s *NetworkService) chatCatalog(peer, library, folder string) (*book.Catalog, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ch, err := s.libraryChannel(peer)
	if err != nil {
		return nil, err
	}
	var sources []remotelibrary.Source
	if err = ch.Call(ctx, "library.list", remotelibrary.Request{}, &sources); err != nil {
		return nil, err
	}
	for _, src := range sources {
		if src.ID != library || src.Chats == "" {
			continue
		}
		var listing remotelibrary.Catalog
		if err = ch.Call(ctx, "library.catalog", remotelibrary.Request{Library: library}, &listing); err != nil {
			return nil, err
		}
		var items []book.ZoteroPDF
		for _, file := range listing.Files {
			p := file.PDF
			p.Filename = file.Relative
			p.Book.ID = file.ID
			p.Book.Version = file.Version
			items = append(items, p)
		}
		cat := book.RemoteCatalog(library, folder, items, listing.Collections, src.Kind == "zotero")
		if folder != "" && cat.Current == "" {
			return nil, chatDenied
		}
		cat.Fetch = func(id string) (string, error) {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			return s.RemotePDF(ctx, peer, library, id, "", "")
		}
		return cat, nil
	}
	return nil, chatDenied
}
