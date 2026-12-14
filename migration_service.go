package main

import (
	"errors"
	"log"
	"sync"

	"hreader/services/chat"
	"hreader/services/config"
	"hreader/services/database"
	"hreader/services/storage"

	"github.com/wailsapp/wails/v3/pkg/application"
)

type MigrationStatus struct {
	State    string                     `json:"state"`
	Progress database.MigrationProgress `json:"progress"`
	Detail   string                     `json:"detail"`
}

// Keep the latest snapshot in Go so a WebView reload cannot lose the outcome.
// The UI reads it every 150 ms; the worker never queues per-file render events.
type MigrationService struct {
	mu     sync.Mutex
	status MigrationStatus
	chats  *chat.ChatService
	window *application.WebviewWindow
	ready  func()
}

func newMigrationService(chats *chat.ChatService, onReady ...func()) *MigrationService {
	m := &MigrationService{chats: chats, status: MigrationStatus{State: "waiting", Progress: database.MigrationProgress{Stage: "scan"}}}
	if len(onReady) > 0 {
		m.ready = onReady[0]
	}
	if !config.NeedsMigration() {
		m.status.Progress.Stage = "open"
		m.initialize(false)
	}
	return m
}

func (m *MigrationService) Status() MigrationStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status
}

func (m *MigrationService) Start() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.status.State != "waiting" && m.status.State != "failed" {
		return
	}
	m.status = MigrationStatus{State: "running", Progress: database.MigrationProgress{Stage: "scan"}}
	go m.initialize(true)
}

func (m *MigrationService) initialize(show bool) {
	var report database.Reporter
	if show {
		report = func(p database.MigrationProgress) {
			m.mu.Lock()
			m.status.Progress = p
			m.mu.Unlock()
		}
	}
	err := config.InitializeWithProgress(report)
	if err == nil {
		err = chat.InitializeAfterStorage(m.chats)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		log.Print(err)
		m.status.State = "failed"
		m.status.Detail = err.Error()
		return
	}
	if m.ready != nil {
		m.ready()
	}
	if show && m.status.Progress.Stage == "publish" {
		m.status.State = "done"
	} else {
		m.status.State = "ready"
	}
}

func (m *MigrationService) EnterLibrary() error {
	m.mu.Lock()
	if m.status.State != "done" && m.status.State != "ready" {
		m.mu.Unlock()
		return errors.New("阅读数据尚未就绪")
	}
	m.status.State = "ready"
	m.mu.Unlock()
	if m.window != nil {
		m.window.SetResizable(true)
		m.window.SetSize(800, 600)
		m.window.Center()
	}
	return nil
}

func (m *MigrationService) OpenDataFolder() error {
	path, err := storage.Path()
	if err != nil {
		return err
	}
	return application.Get().Env.OpenFileManager(path, false)
}
