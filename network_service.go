package main

import (
	"hreader/services/network"
	"hreader/services/storage"
)

type NetworkService struct {
	manager *network.Manager
	err     error
}

func newNetworkService() *NetworkService {
	path, err := storage.Path("network", "identity.json")
	s := &NetworkService{err: err}
	if err == nil {
		s.manager, s.err = network.Start(path)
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
