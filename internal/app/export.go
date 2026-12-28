package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"hreader/services/backup"
)

type ExportProgress struct {
	Stage string `json:"stage"`
	Done  int64  `json:"done"`
	Total int64  `json:"total"`
}
type ExportService struct {
	mu       sync.Mutex
	cancel   context.CancelFunc
	progress ExportProgress
}

func (s *ExportService) Progress() ExportProgress {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.progress
}
func (s *ExportService) Cancel() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		s.cancel()
	}
}
func (s *ExportService) Export(opt backup.Options) (string, error) {
	s.mu.Lock()
	if s.cancel != nil {
		s.mu.Unlock()
		return "", errors.New("已有导出任务正在进行")
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.progress = ExportProgress{Stage: "请选择保存位置"}
	s.mu.Unlock()
	defer func() {
		cancel()
		s.mu.Lock()
		s.cancel = nil
		s.mu.Unlock()
	}()
	name := "H-Reader-" + time.Now().Format("20060102-150405")
	if !opt.Full && len(opt.Paths) == 1 {
		base := filepath.Base(opt.Paths[0])
		name = strings.TrimSuffix(base, filepath.Ext(base))
	}
	path, err := application.Get().Dialog.SaveFile().SetMessage("导出阅读数据").SetFilename(name+".hreader").AddFilter("H-Reader", "*.hreader").CanCreateDirectories(true).PromptForSingleSelection()
	if err != nil && err.Error() == "cancelled by user" {
		return "", nil
	}
	if err != nil || path == "" {
		return "", err
	}
	if !strings.EqualFold(filepath.Ext(path), ".hreader") {
		path += ".hreader"
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			return "", errors.New("文件已存在，请重新选择保存位置")
		}
	}
	err = backup.Export(ctx, path, opt, func(stage string, done, total int64) {
		s.mu.Lock()
		s.progress = ExportProgress{stage, done, total}
		s.mu.Unlock()
	})
	if ctx.Err() != nil && err != nil {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return path, nil
}

// SaveDiagram accepts a raster snapshot only. Never write model-supplied markup.
func (s *ExportService) SaveDiagram(encoded string) (bool, error) {
	if len(encoded) > 32<<20 {
		return false, errors.New("示意图过大")
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return false, err
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width > 4096 || cfg.Height > 4096 {
		return false, errors.New("无效的 PNG 图片")
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return false, err
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return false, err
	}
	path, err := application.Get().Dialog.SaveFile().SetMessage("保存示意图").SetFilename("diagram.png").AddFilter("PNG", "*.png").PromptForSingleSelection()
	if err != nil && err.Error() == "cancelled by user" {
		return false, nil
	}
	if err != nil || path == "" {
		return false, err
	}
	if !strings.EqualFold(filepath.Ext(path), ".png") {
		return false, errors.New("请使用 .png 扩展名")
	}
	err = os.WriteFile(path, buf.Bytes(), 0600)
	return err == nil, err
}
