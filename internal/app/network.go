package app

import (
	"context"
	"encoding/json"
	"errors"
	"hreader/services/book"
	"hreader/services/chat"
	"hreader/services/database"
	"hreader/services/exchange"
	"hreader/services/network"
	"hreader/services/remotelibrary"
	"hreader/services/storage"
	"hreader/services/syncer"
	"log"
	"strings"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

type NetworkService struct {
	chats          *chat.ChatService
	shelf          remotelibrary.Server
	downloads      remotelibrary.Client
	manager        *network.Manager
	sync           *syncer.Service
	automatic      *syncer.AutomaticScheduler
	err            error
	displayVersion atomic.Uint64
}

func newNetworkService(chats *chat.ChatService) *NetworkService {
	path, err := storage.Path("network", "identity.json")
	s := &NetworkService{err: err, sync: syncer.New()}
	s.shelf.Books = &book.BookService{}
	s.chats = chats
	if chats != nil {
		chats.Remote = &chat.RemoteBridge{Call: s.chatCall, Catalog: s.chatCatalog, Sources: s.chatSources, Allowed: s.chatAllowed}
	}
	if err == nil {
		s.sync.OnWrite(func(change syncer.WriteNotice) {
			for _, record := range change.Records {
				if record.Entity == "settings" && strings.HasPrefix(record.ID, "api:") {
					if err := chat.ApplySyncedAPI(chats); err != nil {
						log.Print("同步后重新加载供应商配置失败")
					}
					break
				}
			}
			change.DisplayVersion = s.displayVersion.Add(1)
			if app := application.Get(); app != nil {
				_ = app.Event.Emit("sync:committed", change)
			}
		})
		s.automatic = s.sync.StartAutomaticSync(time.Minute, func(result syncer.AutomaticNotice) {
			if app := application.Get(); app != nil {
				_ = app.Event.Emit("sync:auto-result", result)
			}
		})
		s.manager, s.err = network.Start(path, s.handle, database.RevokeSyncPeer, s.automatic.Connected)
		if s.err != nil {
			s.automatic.Close()
			s.automatic = nil
		} else if !s.manager.PeriodicSyncChecks() {
			s.automatic.SetCheckInterval(0)
		}
	}
	return s
}

// SyncDisplayVersion lets the single desktop window detect missed write notices.
func (s *NetworkService) SyncDisplayVersion() uint64 { return s.displayVersion.Load() }

func (s *NetworkService) stopAutomaticSync() {
	if s.automatic != nil {
		s.automatic.Close()
	}
}

func (s *NetworkService) ConfigurePeriodicSyncChecks(enabled bool) error {
	if s.err != nil {
		return s.err
	}
	if err := s.manager.SetPeriodicSyncChecks(enabled); err != nil {
		return err
	}
	var interval time.Duration
	if enabled {
		interval = time.Minute
	}
	s.automatic.SetCheckInterval(interval)
	return nil
}

func (s *NetworkService) Status() (string, error) {
	if s.err != nil {
		return "", s.err
	}
	return s.manager.Status(), nil
}

func (s *NetworkService) Configure(name string, port int, public bool) error {
	if s.err != nil {
		return s.err
	}
	return s.manager.Configure(name, port, public)
}

func (s *NetworkService) Connect(host string, port int) error {
	if s.err != nil {
		return s.err
	}
	return s.manager.Connect(host, port)
}

func (s *NetworkService) ConnectManual(host string, port int) error {
	if s.err != nil {
		return s.err
	}
	return s.manager.ConnectManual(host, port)
}

func (s *NetworkService) Decide(token string, yes bool, libraries []string, allow, auto bool) error {
	if s.err != nil {
		return s.err
	}
	if yes {
		if err := s.validateLibraries(libraries); err != nil {
			return err
		}
	}
	return s.manager.Decide(token, yes, libraries, allow, auto)
}

func (s *NetworkService) Update(id, host string, port int, remove bool) error {
	if s.err != nil {
		return s.err
	}
	return s.manager.Update(id, host, port, remove)
}

func (s *NetworkService) Refresh() {
	if s.manager != nil {
		s.manager.Refresh()
	}
}

func (s *NetworkService) PreviewSync(ctx context.Context, id string) (string, error) {
	if s.err != nil {
		return "", s.err
	}
	ch, err := s.manager.SyncChannel(id)
	if err != nil {
		return "", err
	}
	p, err := s.sync.Preview(ctx, ch)
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(p)
	return string(data), err
}

func (s *NetworkService) SyncPreviewCurrent(ctx context.Context, id, local, remote, localVersion, remoteVersion string) (bool, error) {
	if s.err != nil {
		return false, s.err
	}
	ch, err := s.manager.SyncChannel(id)
	if err != nil {
		return false, err
	}
	return s.sync.Current(ctx, ch, local, remote, localVersion, remoteVersion)
}

type SyncWriteResponse struct {
	Result syncer.WriteResult
	Error  string
}

func (s *NetworkService) ConfirmSync(ctx context.Context, id, confirmation string, selections map[string]string) (SyncWriteResponse, error) {
	if s.err != nil {
		return SyncWriteResponse{}, s.err
	}
	ch, err := s.manager.SyncChannel(id)
	if err != nil {
		return SyncWriteResponse{}, err
	}
	choices := make(map[string]exchange.Choice, len(selections))
	for profile, selection := range selections {
		choices[profile] = exchange.Choice(selection)
	}
	result, err := s.sync.ConfirmWrite(ctx, ch, confirmation, choices, ch.AutoAllowed())
	return syncWriteResponse(result, err), nil
}

func (s *NetworkService) ResumeSync(ctx context.Context, id string) (SyncWriteResponse, error) {
	if s.err != nil {
		return SyncWriteResponse{}, s.err
	}
	ch, err := s.manager.SyncChannel(id)
	if err != nil {
		return SyncWriteResponse{}, err
	}
	result, err := s.sync.ResumeWrite(ctx, ch)
	return syncWriteResponse(result, err), nil
}

func (s *NetworkService) DefaultSyncStatus(ctx context.Context, id string) (syncer.DefaultSyncStatus, error) {
	if s.err != nil {
		return syncer.DefaultSyncStatus{}, s.err
	}
	ch, connectionErr := s.manager.SyncChannel(id)
	if connectionErr == nil {
		return s.sync.DefaultSyncStatus(ctx, ch), nil
	}
	status := syncer.DefaultSyncStatus{Local: "off", Peer: "unknown"}
	switch {
	case errors.Is(connectionErr, network.ErrDeviceOffline):
		status.Peer = "offline"
	case errors.Is(connectionErr, network.ErrPreviewUnsupported):
		status.Peer = "unsupported"
	}
	err := s.manager.WithPairedPeer(id, func(local, generation string) error {
		value, err := database.ReadSyncDefault(ctx, database.SyncRoundKey{Local: local, Peer: id, Generation: generation})
		if err == nil {
			status.Local = syncer.DefaultSyncSetting(value)
			count, countErr := database.ReadSyncPendingCount(ctx, database.SyncRoundKey{Local: local, Peer: id, Generation: generation})
			status.Pending, status.PendingUnknown = count, countErr != nil
		}
		return err
	})
	return status, err
}

func (s *NetworkService) SetAccess(id string, libraries []string, allow, auto bool) error {
	if s.err != nil {
		return s.err
	}
	if err := s.validateLibraries(libraries); err != nil {
		return err
	}
	return s.manager.SetAccess(id, libraries, allow, auto, func(local, generation string) error {
		_, err := database.CoordinateSyncDefault(context.Background(), database.SyncRoundKey{Local: local, Peer: id, Generation: generation}, 0, true)
		return err
	})
}

func (s *NetworkService) PendingSync(ctx context.Context, id string) (syncer.WriteResult, error) {
	if s.err != nil {
		return syncer.WriteResult{}, s.err
	}
	ch, err := s.manager.SyncChannel(id)
	if err != nil {
		return syncer.WriteResult{}, err
	}
	return s.sync.PendingWrite(ctx, ch)
}

func (s *NetworkService) CancelSyncPreview(id, confirmation string) {
	if s.manager != nil {
		if ch, err := s.manager.SyncChannel(id); err == nil {
			s.sync.CancelWritePreview(ch, confirmation)
		}
	}
}

func syncWriteResponse(result syncer.WriteResult, err error) SyncWriteResponse {
	out := SyncWriteResponse{Result: result}
	if err != nil {
		out.Error = err.Error()
	}
	return out
}
