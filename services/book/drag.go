package book

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

func (a *BookService) DragPDFs(id string, books []BookInfo) error {
	settings, err := a.librarySettings()
	if err != nil {
		return err
	}
	for _, entry := range settings.Libraries {
		if entry.ID == id && id == settings.LastLibraryID && (entry.Kind == folderSource || entry.Kind == zoteroSource) {
			paths, err := dragPaths(entry.Path, books)
			if err != nil {
				return err
			}
			return nativeDrag(paths)
		}
	}
	return errors.New("书库已切换，请重新拖动")
}

func dragPaths(root string, books []BookInfo) ([]string, error) {
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	paths := []string{}
	seen := map[string]bool{}
	for _, b := range books {
		p, err := filepath.EvalSymlinks(b.Path)
		if err != nil || !inside(root, p) || !strings.EqualFold(filepath.Ext(p), ".pdf") {
			return nil, errors.New("只能拖出当前书库的 PDF")
		}
		info, err := os.Lstat(b.Path)
		if err != nil || !info.Mode().IsRegular() || fileVersion(info) != b.Version {
			return nil, errors.New("文件已变化，请刷新后重试")
		}
		if !seen[p] {
			paths = append(paths, p)
			seen[p] = true
		}
	}
	if len(paths) == 0 {
		return nil, errors.New("请选择 PDF")
	}
	return paths, nil
}
