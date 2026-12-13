package main

import (
	"context"
	"encoding/json"
	"hreader/services/database"
	"hreader/services/network"
	"hreader/services/storage"
	"hreader/services/syncer"
)

type NetworkService struct {
	manager *network.Manager
	sync    *syncer.Service
	err     error
}

func newNetworkService() *NetworkService {
	path, err := storage.Path("network", "identity.json")
	s := &NetworkService{err: err, sync: syncer.New()}
	if err == nil {
		s.manager, s.err = network.Start(path, s.sync.Handle, database.RevokeSyncPeer)
	}
	return s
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

func (s *NetworkService) Decide(token string, yes bool) error {
	if s.err != nil {
		return s.err
	}
	return s.manager.Decide(token, yes)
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
	ch, err := s.manager.PreviewChannel(id)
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
	ch, err := s.manager.PreviewChannel(id)
	if err != nil {
		return false, err
	}
	return s.sync.Current(ctx, ch, local, remote, localVersion, remoteVersion)
}
