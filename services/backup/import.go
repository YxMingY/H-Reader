package backup

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"hreader/services/database"
	"hreader/services/exchange"
)

type Preview struct {
	File        string              `json:"file"`
	Scope       string              `json:"scope"`
	Created     string              `json:"created"`
	Device      string              `json:"device"`
	Mode        string              `json:"mode"`
	Books       int64               `json:"books"`
	Providers   bool                `json:"providers"`
	Preferences bool                `json:"preferences"`
	Added       int                 `json:"added"`
	Updated     int                 `json:"updated"`
	Deleted     int                 `json:"deleted"`
	Skipped     int                 `json:"skipped"`
	Branches    int                 `json:"branches"`
	Conflicts   []exchange.Conflict `json:"conflicts"`
}

type Import struct {
	dir, name       string
	manifest        Manifest
	files           map[string][]byte
	incoming, local exchange.State
	snap            database.Snapshot
	mode            string
}

func (i *Import) Close() {
	if i != nil && i.dir != "" {
		os.RemoveAll(i.dir)
		i.dir = ""
	}
}

func Prepare(ctx context.Context, path string) (*Import, error) {
	dir, err := os.MkdirTemp("", "hreader-import-*")
	if err != nil {
		return nil, err
	}
	i := &Import{dir: dir, name: filepath.Base(path)}
	i.manifest, i.incoming, i.files, err = unpackArchive(ctx, path, dir)
	if err != nil {
		i.Close()
		return nil, err
	}
	return i, nil
}

func (i *Import) plan(mode string, choices map[string]string) (exchange.Plan, error) {
	opt := exchange.Options{Choices: map[string]exchange.Choice{}}
	for id, c := range choices {
		opt.Choices[id] = exchange.Choice(c)
	}
	switch mode {
	case "restore":
		_, modePresent := i.incoming.Records[exchange.Key{Entity: "settings", ID: "preferences:pdfReadingMode"}]
		return exchange.Restore(i.local, i.incoming, i.manifest.Scope == "full", i.manifest.Providers, modePresent, opt)
	case "new":
		opt.OnlyNew = true
	case "merge":
	default:
		return exchange.Plan{}, errors.New("未知的导入方式")
	}
	return exchange.Merge(i.local, i.incoming, opt)
}

func (i *Import) Preview(ctx context.Context, mode string) (Preview, error) {
	i.mode = ""
	f, err := os.CreateTemp(i.dir, "local-*.db")
	if err != nil {
		return Preview{}, err
	}
	path := f.Name()
	defer os.Remove(path)
	if err = f.Close(); err != nil {
		return Preview{}, err
	}
	i.snap, err = database.SnapshotTo(ctx, path, nil, true, true)
	if err != nil {
		return Preview{}, err
	}
	db, err := openSnapshot(path)
	if err != nil {
		return Preview{}, err
	}
	defer db.Close()
	i.local, err = exchange.ReadSnapshot(ctx, db, i.snap.Files)
	if err != nil {
		return Preview{}, err
	}
	p, err := i.plan(mode, nil)
	if err != nil {
		return Preview{}, err
	}
	i.mode = mode
	m := i.manifest
	return Preview{File: i.name, Mode: mode, Scope: m.Scope, Created: m.Created.Format(time.RFC3339), Device: m.Device, Books: m.Counts["books"], Providers: m.Providers, Preferences: m.Preferences && mode != "new", Added: len(p.Added), Updated: len(p.Updated), Deleted: len(p.Deleted), Skipped: p.Skipped, Branches: p.Branches, Conflicts: p.Conflicts}, nil
}

func (i *Import) Commit(ctx context.Context, choices map[string]string, prefs bool) (string, error) {
	if i.dir == "" || i.mode == "" {
		return "", errors.New("请先预览备份")
	}
	p, err := i.plan(i.mode, choices)
	if err != nil {
		return "", err
	}
	if len(p.Conflicts) > 0 {
		return "", errors.New("请为每个 API Key 选择来源")
	}
	files, err := settingsFiles(p, i.snap.Files, i.files, prefs && i.manifest.Preferences && i.mode != "new")
	if err != nil {
		return "", err
	}
	saved := ""
	if i.mode == "restore" {
		dir := filepath.Join(filepath.Dir(i.snap.Dir), "backups", "restore")
		if err = os.MkdirAll(dir, 0700); err != nil {
			return "", err
		}
		saved = filepath.Join(dir, time.Now().Format("20060102-150405")+"-"+uuid.NewString()+".hreader")
		if err = Export(ctx, saved, Options{Full: true, Providers: true, Preferences: true}, nil); err != nil {
			return "", fmt.Errorf("恢复前备份失败: %w", err)
		}
	}
	assets := map[string]int64{}
	for _, k := range slices.Concat(p.Added, p.Updated) {
		if k.Entity != "chat_sessions" {
			continue
		}
		for _, hash := range p.Result.Chats[k.ID].Assets {
			if _, done := assets[hash]; done {
				continue
			}
			if err = ctx.Err(); err != nil {
				return saved, err
			}
			assets[hash], err = publishAsset(i.dir, i.snap.Dir, hash)
			if err != nil {
				return saved, err
			}
		}
	}
	commit := database.CommitImport
	if i.mode == "restore" {
		commit = database.CommitRestore
	}
	err = commit(i.snap, files, func(tx *sql.Tx) error { return writePlan(tx, i.snap.Device, p, assets) })
	if err == nil {
		i.Close()
	} else if errors.Is(err, database.ErrPreviewStale) {
		i.mode = ""
	}
	return saved, err
}

// Verify typed asset references against their own session, not just the ZIP.
func validateImages(h exchange.History) error {
	allowed := map[string]bool{}
	for _, id := range h.Assets {
		allowed[id] = true
	}
	var visit func(any) error
	visit = func(v any) error {
		switch x := v.(type) {
		case map[string]any:
			if id, ok := x["hreader_asset"].(string); ok && !allowed[id] {
				return errors.New("会话引用了未包含的附件")
			}
			for _, child := range x {
				if err := visit(child); err != nil {
					return err
				}
			}
		case []any:
			for _, child := range x {
				if err := visit(child); err != nil {
					return err
				}
			}
		}
		return nil
	}
	verify := func(data string) error {
		if !strings.Contains(data, "hreader_asset") {
			return nil
		}
		var v any
		if err := json.Unmarshal([]byte(data), &v); err != nil {
			return err
		}
		return visit(v)
	}
	for _, msg := range h.Messages {
		if err := verify(msg.Data); err != nil {
			return err
		}
	}
	return verify(h.State)
}
