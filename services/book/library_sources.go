package book

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/google/uuid"

	"hreader/services/config"
)

const (
	folderSource  = "folder"
	zoteroSource  = "zotero"
	pendingSource = "pending"
)

type LibraryList struct {
	Entries         []config.LibraryEntry `json:"entries"`
	LastID          string                `json:"lastId"`
	NeedsOnboarding bool                  `json:"needsOnboarding"`
}

func (a *BookService) GetLibraryList() (LibraryList, error) {
	settings, err := a.librarySettings()
	return LibraryList{
		Entries: settings.Libraries, LastID: settings.LastLibraryID,
		NeedsOnboarding: !settings.Onboarded && settings.LastLibraryID == "",
	}, err
}

func (a *BookService) librarySettings() (config.LibrarySettings, error) {
	cfg := config.GetConfig()
	legacy, err := cfg.ReadLibrarySettings()
	if err != nil || legacy.Libraries != nil {
		return legacy, err
	}

	entries := []config.LibraryEntry{}
	var folderID, zoteroID string
	if legacy.Folder != "" {
		kind := folderSource
		if legacy.Source == "" {
			var err error
			kind, err = detectLegacyLibraryType(legacy.Folder)
			if err != nil {
				kind = pendingSource
			}
		}
		entry := newLibraryEntry(kind, legacy.Folder)
		entries = append(entries, entry)
		if kind == zoteroSource {
			zoteroID = entry.ID
		} else {
			folderID = entry.ID
		}
	}
	if legacy.ZoteroDir != "" {
		if index := libraryIndex(entries, zoteroSource, legacy.ZoteroDir); index >= 0 {
			zoteroID = entries[index].ID
		} else {
			entry := newLibraryEntry(zoteroSource, legacy.ZoteroDir)
			entries = append(entries, entry)
			zoteroID = entry.ID
		}
	}
	lastID := folderID
	if legacy.Source == zoteroSource || legacy.Source == "" && folderID == "" {
		lastID = zoteroID
	}

	err = cfg.UpdateLibrarySettings(func(settings *config.LibrarySettings) error {
		// Another call may have completed the migration while the old paths were checked.
		if settings.Libraries == nil {
			// Keep the legacy fields so opening an older build does not lose its folder.
			settings.Libraries = entries
			settings.LastLibraryID = lastID
			settings.Onboarded = len(entries) > 0
		}
		return nil
	})
	if err != nil {
		return config.LibrarySettings{}, err
	}
	return cfg.ReadLibrarySettings()
}

func (a *BookService) AddLibrary(kind, path string) (config.LibraryEntry, error) {
	if path == "" {
		return config.LibraryEntry{}, errors.New("请选择书库目录")
	}
	root, err := filepath.Abs(path)
	if err != nil {
		return config.LibraryEntry{}, err
	}
	switch kind {
	case "auto":
		if zoteroRoot, zoteroErr := a.resolveZoteroDir(root); zoteroErr == nil {
			root, kind = zoteroRoot, zoteroSource
		} else {
			kind, err = folderSource, checkLibraryFolder(root)
		}
	case folderSource:
		err = checkLibraryFolder(root)
	case zoteroSource:
		root, err = a.resolveZoteroDir(root)
	default:
		err = errors.New("未知的书库类型")
	}
	if err != nil {
		return config.LibraryEntry{}, err
	}
	// Native macOS pickers may return /private/tmp for a saved /tmp path.
	// Resolve aliases outside the settings lock so a slow volume cannot block writes.
	saved, err := a.librarySettings()
	if err != nil {
		return config.LibraryEntry{}, err
	}
	if dest, statErr := os.Stat(root); statErr == nil {
		for _, e := range saved.Libraries {
			if e.Kind != kind {
				continue
			}
			if old, err := os.Stat(e.Path); err == nil && os.SameFile(old, dest) {
				return e, nil
			}
		}
	}
	entry := newLibraryEntry(kind, root)
	err = config.GetConfig().UpdateLibrarySettings(func(settings *config.LibrarySettings) error {
		if index := libraryIndex(settings.Libraries, kind, root); index >= 0 {
			entry = settings.Libraries[index]
		} else if index := libraryIndex(settings.Libraries, pendingSource, root); index >= 0 {
			settings.Libraries[index].Kind = kind
			entry = settings.Libraries[index]
		} else {
			settings.Libraries = append(settings.Libraries, entry)
		}
		return nil
	})
	return entry, err
}

func (a *BookService) ResolveLibraryType(id string) (config.LibraryEntry, error) {
	settings, err := a.librarySettings()
	if err != nil {
		return config.LibraryEntry{}, err
	}
	byID := func(entry config.LibraryEntry) bool { return entry.ID == id }
	index := slices.IndexFunc(settings.Libraries, byID)
	if index < 0 {
		return config.LibraryEntry{}, errors.New("书库记录已移除")
	}
	entry := settings.Libraries[index]
	if entry.Kind != pendingSource {
		return entry, nil
	}
	// Probe the directory before taking the configuration write lock.
	kind, err := detectLegacyLibraryType(entry.Path)
	if err != nil {
		return config.LibraryEntry{}, err
	}
	err = config.GetConfig().UpdateLibrarySettings(func(latest *config.LibrarySettings) error {
		index := slices.IndexFunc(latest.Libraries, byID)
		if index < 0 {
			return errors.New("书库记录已移除")
		}
		if latest.Libraries[index].Kind == pendingSource {
			latest.Libraries[index].Kind = kind
		}
		entry = latest.Libraries[index]
		return nil
	})
	return entry, err
}

func detectLegacyLibraryType(path string) (string, error) {
	info, err := os.Stat(filepath.Join(path, "zotero.sqlite"))
	if err == nil && info.Mode().IsRegular() {
		return zoteroSource, nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("无法识别书库类型：%w", err)
	}
	if err := checkLibraryFolder(path); err != nil {
		return "", err
	}
	return folderSource, nil
}

func (a *BookService) RememberLibrary(id string) error {
	if _, err := a.librarySettings(); err != nil {
		return err
	}
	return config.GetConfig().UpdateLibrarySettings(func(settings *config.LibrarySettings) error {
		index := slices.IndexFunc(settings.Libraries, func(entry config.LibraryEntry) bool { return entry.ID == id })
		if index < 0 {
			return errors.New("书库记录已移除")
		}
		settings.LastLibraryID = id
		settings.Onboarded = true
		entry := settings.Libraries[index]
		settings.Folder = entry.Path
		settings.Source = entry.Kind
		if entry.Kind == zoteroSource {
			settings.ZoteroDir = entry.Path
		}
		return nil
	})
}

func (a *BookService) RemoveLibrary(id string) error {
	if _, err := a.librarySettings(); err != nil {
		return err
	}
	return config.GetConfig().UpdateLibrarySettings(func(settings *config.LibrarySettings) error {
		settings.Libraries = slices.DeleteFunc(settings.Libraries, func(entry config.LibraryEntry) bool {
			return entry.ID == id
		})
		if settings.LastLibraryID == id {
			settings.Onboarded = true
			settings.LastLibraryID = ""
			settings.Folder = ""
			settings.Source = ""
		}
		return nil
	})
}

func newLibraryEntry(kind, path string) config.LibraryEntry {
	path = filepath.Clean(path)
	name := filepath.Base(path)
	if name == "." || name == string(filepath.Separator) {
		name = path
	}
	return config.LibraryEntry{ID: uuid.NewString(), Name: name, Kind: kind, Path: path}
}

func libraryIndex(entries []config.LibraryEntry, kind, path string) int {
	path = filepath.Clean(path)
	return slices.IndexFunc(entries, func(entry config.LibraryEntry) bool {
		return entry.Kind == kind && (entry.Path == path || runtime.GOOS == "windows" && strings.EqualFold(entry.Path, path))
	})
}

func checkLibraryFolder(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("无法打开书库目录：%w", err)
	}
	if !info.IsDir() {
		return errors.New("请选择书库文件夹")
	}
	return nil
}
