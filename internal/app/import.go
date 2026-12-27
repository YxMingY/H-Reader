package app

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"hreader/services/backup"
	"hreader/services/chat"
	"hreader/services/config"
)

type ImportService struct {
	mu      sync.Mutex
	current *backup.Import
	chats   *chat.ChatService
}

func (s *ImportService) Cancel() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.current.Close()
	s.current = nil
}

func (s *ImportService) Choose() (*backup.Preview, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.current.Close()
	s.current = nil
	path, err := application.Get().Dialog.OpenFile().SetTitle("导入阅读数据").AddFilter("H-Reader", "*.hreader").CanChooseFiles(true).CanChooseDirectories(false).PromptForSingleSelection()
	if err != nil && err.Error() == "cancelled by user" {
		return nil, nil
	}
	if err != nil || path == "" {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	job, err := backup.Prepare(ctx, path)
	if err != nil {
		return nil, err
	}
	preview, err := job.Preview(ctx, "merge")
	if err != nil {
		job.Close()
		return nil, err
	}
	s.current = job
	return &preview, nil
}

func (s *ImportService) Preview(mode string) (backup.Preview, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current == nil {
		return backup.Preview{}, errors.New("请重新选择文件")
	}
	return s.current.Preview(context.Background(), mode)
}

func (s *ImportService) Confirm(choices map[string]string, prefs bool) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current == nil {
		return "", errors.New("请重新选择文件")
	}
	saved, err := s.current.Commit(context.Background(), choices, prefs)
	if err != nil {
		return "", err
	}
	s.current = nil
	config.InvalidateConfigCache()
	if err = chat.InitializeAfterStorage(s.chats); err != nil {
		return saved, errors.New("数据已导入，配置刷新失败，请重启应用")
	}
	return saved, nil
}
