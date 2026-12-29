package app

import (
	"errors"

	"hreader/services/database"
	"hreader/services/update"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func newUpdateService(imports *ImportService, exports *ExportService) *update.Service {
	return update.NewService(func() error {
		busy := errors.New("请等待导入或导出完成后再更新。")
		if !imports.mu.TryLock() {
			return busy
		}
		defer imports.mu.Unlock()
		if imports.current != nil || !exports.mu.TryLock() {
			return busy
		}
		defer exports.mu.Unlock()
		if exports.cancel != nil {
			return busy
		}
		if err := database.EndReading("", -1); err != nil {
			return errors.New("保存阅读进度失败，已取消重启。")
		}
		return nil
	}, func() { application.Get().Quit() })
}
