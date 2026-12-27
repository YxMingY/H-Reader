package backup

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"hreader/services/config"
	"hreader/services/database"
	"hreader/services/exchange"
)

const maxPackage = 16 << 30

var assetName = regexp.MustCompile("^assets/[0-9a-f]{64}$")
var bookHash = regexp.MustCompile("^[0-9a-f]{40}$")

// The only extracted names are fixed internal names and validated hashes.
func unpackArchive(ctx context.Context, path, dir string) (Manifest, exchange.State, map[string][]byte, error) {
	var m Manifest
	files := map[string][]byte{}
	fail := func(err error) (Manifest, exchange.State, map[string][]byte, error) {
		return m, exchange.State{}, nil, err
	}
	z, err := zip.OpenReader(path)
	if err != nil {
		return fail(err)
	}
	defer z.Close()
	if len(z.File) > 100000 {
		return fail(fmt.Errorf("备份条目过多"))
	}
	sums := map[string]checksum{}
	var checks []byte
	left := int64(maxPackage)
	for _, f := range z.File {
		if err = ctx.Err(); err != nil {
			return fail(err)
		}
		name := f.Name
		_, seen := sums[name]
		if seen || !f.Mode().IsRegular() || f.Flags&1 != 0 {
			return fail(fmt.Errorf("重复或非法备份条目"))
		}
		var limit int64
		switch name {
		case "checksums.json":
			limit = 32 << 20
		case database.PromptFile:
			// Two independent 8 MiB values plus the versioned JSON envelope.
			limit = (16 << 20) + 1024
		case "manifest.json", "data/providers.json", "config/preferences.json":
			limit = 8 << 20
		case "data/snapshot.db":
			limit = 2 << 30
		default:
			if !assetName.MatchString(name) {
				return fail(fmt.Errorf("未知的备份条目"))
			}
			limit = 512 << 20
		}
		if f.UncompressedSize64 > uint64(min(limit, left)) {
			return fail(fmt.Errorf("备份解压大小超限"))
		}
		left -= int64(f.UncompressedSize64)
		r, err := f.Open()
		if err != nil {
			return fail(err)
		}
		src := io.LimitReader(reader{ctx, r}, int64(f.UncompressedSize64)+1)
		h := sha256.New()
		var n int64
		if name == "data/snapshot.db" || assetName.MatchString(name) {
			out, e := os.OpenFile(filepath.Join(dir, filepath.Base(name)), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if e != nil {
				r.Close()
				return fail(e)
			}
			n, err = io.Copy(io.MultiWriter(out, h), src)
			if e = out.Close(); err == nil {
				err = e
			}
		} else {
			var b []byte
			b, err = io.ReadAll(src)
			n = int64(len(b))
			h.Write(b)
			if name == "checksums.json" {
				checks = b
			} else {
				files[name] = b
			}
		}
		r.Close()
		if err != nil || uint64(n) != f.UncompressedSize64 {
			return fail(fmt.Errorf("备份条目损坏 %s", name))
		}
		sums[name] = checksum{fmt.Sprintf("%x", h.Sum(nil)), n}
	}
	delete(sums, "checksums.json")
	var wanted map[string]checksum
	if json.Unmarshal(checks, &wanted) != nil || len(wanted) != len(sums) {
		return fail(fmt.Errorf("备份校验清单错误"))
	}
	for name, sum := range sums {
		if wanted[name] != sum || assetName.MatchString(name) && sum.SHA256 != filepath.Base(name) {
			return fail(fmt.Errorf("校验失败 %s", name))
		}
	}
	if json.Unmarshal(files["manifest.json"], &m) != nil || m.Format != 1 || (m.Schema != 1 && m.Schema != 2) || m.Device == "" || m.Created.IsZero() || (m.Scope != "full" && m.Scope != "books") {
		return fail(fmt.Errorf("不支持的备份格式或版本"))
	}
	delete(files, "manifest.json")
	if (m.Scope == "books" && len(files) != 0) || m.Providers != (files["data/providers.json"] != nil) || m.Preferences && files["config/preferences.json"] == nil {
		return fail(fmt.Errorf("配置与备份范围不符"))
	}
	if m.Providers {
		var api config.APISettings
		if json.Unmarshal(files["data/providers.json"], &api) != nil || api.Version != 2 {
			return fail(fmt.Errorf("供应商配置版本无效"))
		}
		ids := map[string]bool{}
		for _, profile := range api.Profiles {
			if profile.ID == "" || ids[profile.ID] || profile.Provider == "" {
				return fail(fmt.Errorf("供应商配置标识无效"))
			}
			ids[profile.ID] = true
		}
	}
	db, err := openSnapshot(filepath.Join(dir, "snapshot.db"))
	if err != nil {
		return fail(err)
	}
	defer db.Close()
	if err = validateDB(ctx, db, m, sums); err != nil {
		return fail(err)
	}
	if files[database.PromptFile] == nil {
		var hasVersions bool
		if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM record_versions WHERE entity='settings' AND record_id IN (?,?))`, config.SidebarPromptID, config.InlinePromptID).Scan(&hasVersions); err != nil {
			return fail(err)
		}
		if hasVersions {
			return fail(fmt.Errorf("备份缺少提示词配置"))
		}
	}
	// Older full backups stored both overrides alongside local preferences.
	if m.Preferences && files[database.PromptFile] == nil {
		var prefs map[string]string
		if err := json.Unmarshal(files["config/preferences.json"], &prefs); err != nil {
			return fail(err)
		}
		legacy := config.PromptSettings{Version: 1, Sidebar: prefs[config.LegacySidebarPrompt], Inline: prefs[config.LegacyInlinePrompt]}
		if legacy.Sidebar != "" || legacy.Inline != "" {
			files[database.PromptFile], _ = json.Marshal(legacy)
		}
	}
	state, err := exchange.ReadSnapshot(ctx, db, files)
	if err != nil {
		return fail(err)
	}
	if err = validateState(state, m); err != nil {
		return fail(err)
	}
	return m, state, files, nil
}

func openSnapshot(path string) (*sql.DB, error) {
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	u := url.URL{Scheme: "file", Path: p, RawQuery: "mode=ro&immutable=1&_pragma=query_only(1)&_pragma=trusted_schema(0)"}
	db, err := sql.Open("sqlite", u.String())
	if err == nil {
		db.SetMaxOpenConns(1)
	}
	return db, err
}

var layout = map[string]string{
	"books":            "hash text,metadata",
	"reading_progress": "book_hash text,page int,updated_at text",
	"notes":            "book_hash text,id text,payload text",
	"annotations":      "book_hash text,id text,payload text",
	"highlights":       "book_hash text,id text,payload text",
	"chat_sessions":    "key text,book_hash text,inline int,id text,updated_at text,payload text",
	"chat_messages":    "id text,session_key text,position int,payload text",
	"chat_states":      "session_key text,payload text",
	"inline_anchors":   "session_key text,payload text",
	"session_assets":   "session_key text,hash text",
	"assets":           "hash text,size int",
	"chat_rollbacks":   "id text,session_key text,cutoff int,old_tip text",
	"chat_branches":    "session_key text,fork_id text,branch_key text",
	"record_versions":  "change_id text,device_id text,origin_seq int,entity text,record_id text,operation text,changed_ms int",
}

func normalize(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(strings.ReplaceAll(s, "\"", ""))), "")
}
func validateDB(ctx context.Context, db *sql.DB, m Manifest, sums map[string]checksum) error {
	var version int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version != 1 {
		return fmt.Errorf("不支持的快照版本")
	}
	rows, err := db.QueryContext(ctx, "SELECT type,name,sql FROM sqlite_schema")
	if err != nil {
		return err
	}
	defer rows.Close()
	seen := map[string]bool{}
	for rows.Next() {
		var kind, name, ddl string
		if err = rows.Scan(&kind, &name, &ddl); err != nil {
			return err
		}
		expected := layout[name]
		if name == "reading_progress" && normalize(ddl) == normalize("CREATE TABLE reading_progress("+expected+",viewport text)") {
			expected += ",viewport text"
		}
		if kind != "table" || expected == "" || seen[name] || normalize(ddl) != normalize("CREATE TABLE "+name+"("+expected+")") {
			return fmt.Errorf("快照包含不支持的数据库结构")
		}
		seen[name] = true
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if len(seen) != len(layout) || len(m.Counts) != len(layout) {
		return fmt.Errorf("快照缺少数据表")
	}
	var check string
	if err = db.QueryRowContext(ctx, "PRAGMA quick_check(1)").Scan(&check); err != nil || check != "ok" {
		return fmt.Errorf("快照完整性检查失败")
	}
	for name := range layout {
		var count int64
		expected, ok := m.Counts[name]
		if err = db.QueryRowContext(ctx, "SELECT count(*) FROM "+name).Scan(&count); err != nil || !ok || count != expected {
			return fmt.Errorf("记录数量不符 %s", name)
		}
	}
	for table, columns := range map[string]string{
		"books": "hash", "notes": "book_hash,id", "annotations": "book_hash,id", "highlights": "book_hash,id",
		"reading_progress": "book_hash", "chat_sessions": "key", "chat_states": "session_key", "inline_anchors": "session_key",
		"session_assets": "session_key,hash", "assets": "hash", "chat_rollbacks": "id", "chat_branches": "session_key,fork_id",
	} {
		var dup int
		if err = db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM "+table+" GROUP BY "+columns+" HAVING count(*)>1)").Scan(&dup); err != nil || dup != 0 {
			return fmt.Errorf("快照存在重复记录 %s", table)
		}
	}
	for _, q := range []string{
		"SELECT change_id FROM record_versions GROUP BY change_id HAVING count(*)>1",
		"SELECT origin_seq FROM record_versions GROUP BY device_id,origin_seq HAVING count(*)>1",
		"SELECT key FROM chat_sessions WHERE book_hash IS NULL AND inline=1",
		"SELECT session_key FROM inline_anchors EXCEPT SELECT key FROM chat_sessions WHERE inline=1",
		"SELECT session_key FROM chat_states WHERE NOT json_valid(payload)",
		"SELECT session_key FROM inline_anchors WHERE NOT json_valid(payload)",
		"SELECT id FROM chat_messages GROUP BY id HAVING count(*)>1",
		"SELECT entity FROM record_versions GROUP BY entity,record_id HAVING count(*)>1",
		"SELECT change_id FROM record_versions WHERE operation NOT IN ('insert','update','delete') OR origin_seq<=0 OR changed_ms<0 OR change_id='' OR device_id=''",
		"SELECT session_key FROM chat_messages GROUP BY session_key HAVING min(position)<>0 OR max(position)<>count(*)-1 OR count(DISTINCT position)<>count(*)",
		"SELECT key FROM chat_sessions WHERE key<>(CASE WHEN inline=1 THEN 'inline:' ELSE 'chat:' END)||coalesce(book_hash,'')||':'||id OR id='' OR inline NOT IN (0,1)",
		"SELECT hash FROM session_assets EXCEPT SELECT hash FROM assets",
		"SELECT hash FROM assets EXCEPT SELECT hash FROM session_assets",
		"SELECT book_hash FROM reading_progress WHERE page<1",
	} {
		var bad int
		if err = db.QueryRowContext(ctx, "SELECT EXISTS("+q+")").Scan(&bad); err != nil || bad != 0 {
			return fmt.Errorf("快照存在无效记录或引用")
		}
	}
	rows, err = db.QueryContext(ctx, "SELECT hash,size FROM assets")
	if err != nil {
		return err
	}
	defer rows.Close()
	n := 0
	for name := range sums {
		if assetName.MatchString(name) {
			n++
		}
	}
	for rows.Next() {
		var hash string
		var size int64
		if err = rows.Scan(&hash, &size); err != nil {
			return err
		}
		if !assetName.MatchString("assets/"+hash) || sums["assets/"+hash] != (checksum{hash, size}) {
			return fmt.Errorf("附件缺失或损坏")
		}
		n--
	}
	if n != 0 {
		return fmt.Errorf("附件数量不符")
	}
	return rows.Err()
}

func validateState(s exchange.State, m Manifest) error {
	if err := exchange.ValidateTrees(s); err != nil {
		return err
	}
	books := map[string]bool{}
	for k := range s.Records {
		if k.Entity == "books" && bookHash.MatchString(k.ID) {
			books[k.ID] = true
		}
	}
	if m.Scope == "books" && len(books) == 0 {
		return fmt.Errorf("选书备份为空")
	}
	for k, r := range s.Records {
		hash, id, _ := strings.Cut(k.ID, ":")
		switch k.Entity {
		case "settings":
			if m.Scope != "full" || k.ID != "preferences:pdfReadingMode" && !config.IsPromptID(k.ID) && (!m.Providers || !strings.HasPrefix(k.ID, "api:")) {
				return fmt.Errorf("配置超出备份范围")
			}
			continue
		case "books", "reading_progress":
			hash = k.ID
		case "chat_sessions":
			if hash != "chat" && hash != "inline" {
				return fmt.Errorf("会话类型无效")
			}
			hash, id, _ = strings.Cut(id, ":")
			if id == "" {
				return fmt.Errorf("会话 ID 缺失")
			}
			if r.Data != "" {
				var header struct {
					ID      string `json:"id"`
					Session string `json:"session_id"`
				}
				if json.Unmarshal([]byte(r.Data), &header) != nil || strings.HasPrefix(k.ID, "chat:") && header.Session != id || strings.HasPrefix(k.ID, "inline:") && (header.ID != id || s.Chats[k.ID].Anchor == "") {
					return fmt.Errorf("会话标识或锚点错误")
				}
			}
			if hash == "" && m.Scope == "full" && strings.HasPrefix(k.ID, "chat:") {
				continue
			}
		default:
			if id == "" {
				return fmt.Errorf("阅读记录缺少 ID")
			}
		}
		if !books[hash] || (k.Entity == "books" || k.Entity == "reading_progress") && !bookHash.MatchString(k.ID) {
			return fmt.Errorf("记录引用了不存在的书籍")
		}
	}
	for _, h := range s.Chats {
		if err := exchange.ValidateImages(h); err != nil {
			return err
		}
	}
	for f, target := range s.Branches {
		prefix := strings.SplitN(f.Session, ":", 3)
		if len(prefix) != 3 || prefix[0] != "chat" || !strings.HasPrefix(target, "chat:"+prefix[1]+":") {
			return fmt.Errorf("分支超出会话范围")
		}
		if _, ok := s.Chats[f.Session]; !ok || f.Session == target {
			return fmt.Errorf("分支引用无效")
		}
		if _, ok := s.Chats[target]; !ok {
			return fmt.Errorf("分支会话缺失")
		}
	}
	return nil
}
