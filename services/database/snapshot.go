package database

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// Snapshot contains portable business tables only. Dir is never serialized.
type Snapshot struct {
	Device   string
	Sequence int64
	Dir      string
	Counts   map[string]int64
	Assets   map[string]int64
	Files    map[string][]byte
}

// Version is a cheap, portable validity token for a read-only snapshot.
// It deliberately includes the local device identity, so a restored database
// with a reused sequence cannot validate a snapshot from the old database.
type Version struct {
	Reading  string `json:",omitempty"`
	Device   string
	Sequence int64
	Config   string
	Epoch    string
}

func (v Version) String() string {
	// Keep the V2 peer's version-token encoding. The configuration HMAC
	// changes when a restore rotates the profile epoch and secret.
	token := v.Device + ":" + fmt.Sprint(v.Sequence) + ":" + v.Config
	if v.Reading != "" {
		token += ":" + v.Reading
	}
	return token
}

func CurrentVersion(ctx context.Context) (Version, error) {
	s, err := Current()
	if err != nil {
		return Version{}, err
	}
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return Version{}, err
	}
	defer conn.Close()
	version, _, _, err := readProfileVersion(ctx, s, conn)
	return version, err
}

func readProfileVersion(ctx context.Context, s *Store, conn querier) (Version, map[string][]byte, []byte, error) {
	var version Version
	var secret []byte
	if err := conn.QueryRowContext(ctx, `SELECT devices.id,(SELECT coalesce(max(seq),0) FROM change_log),epoch,config_secret
		FROM devices CROSS JOIN sync_profile WHERE local=1 AND sync_profile.id=1`).Scan(&version.Device, &version.Sequence, &version.Epoch, &secret); err != nil {
		return Version{}, nil, nil, err
	}
	files := map[string][]byte{}
	for _, name := range []string{"data/providers.json", "config/preferences.json", PromptFile} {
		data, err := os.ReadFile(filepath.Join(filepath.Dir(s.dir), name))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return Version{}, nil, nil, err
		}
		files[name] = data
	}
	version.Reading = s.reading.hash
	version.Config = configVersion(files, secret)
	return version, files, secret, nil
}

func configVersion(files map[string][]byte, secret []byte) string {
	hash := hmac.New(sha256.New, secret)
	for _, name := range []string{"data/providers.json", "config/preferences.json", PromptFile} {
		data, ok := files[name]
		if !ok {
			_, _ = hash.Write([]byte(name + "\x00missing\x00"))
			continue
		}
		_, _ = fmt.Fprintf(hash, "%s\x00%d\x00", name, len(data))
		_, _ = hash.Write(data)
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// SnapshotTo populates an empty file. nil hashes means the entire profile.
func SnapshotTo(ctx context.Context, path string, hashes []string, providers, prefs bool) (Snapshot, error) {
	var snap Snapshot
	s, err := Current()
	if err != nil {
		return snap, err
	}
	snap = Snapshot{Dir: s.dir, Counts: map[string]int64{}, Assets: map[string]int64{}, Files: map[string][]byte{}}
	db, err := connect(path)
	if err != nil {
		return snap, err
	}
	defer db.Close()
	src := filepath.ToSlash(filepath.Join(s.dir, "hreader.db"))
	if !strings.HasPrefix(src, "/") {
		src = "/" + src
	}
	uri := url.URL{Scheme: "file", Path: src, RawQuery: "mode=ro"}
	if _, err = db.ExecContext(ctx, "ATTACH DATABASE ? AS src", uri.String()); err != nil {
		return snap, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return snap, err
	}
	defer tx.Rollback()
	// Briefly serialize with JSON publishers while pinning a WAL read snapshot.
	// The expensive table copies run on a separate connection.
	err = func() error {
		lock, err := s.db.Conn(ctx)
		if err != nil {
			return err
		}
		defer lock.Close()
		if err = tx.QueryRowContext(ctx, "SELECT id,(SELECT coalesce(max(seq),0) FROM src.change_log) FROM src.devices WHERE local=1").Scan(&snap.Device, &snap.Sequence); err != nil {
			return err
		}
		if hashes != nil {
			return nil
		}
		return snap.readConfig(providers, prefs)
	}()
	if err != nil {
		return snap, err
	}
	if _, err = tx.ExecContext(ctx, "PRAGMA main.user_version=1; CREATE TEMP TABLE chosen(hash TEXT PRIMARY KEY)"); err != nil {
		return snap, err
	}
	full := hashes == nil
	if full {
		_, err = tx.ExecContext(ctx, "INSERT INTO chosen SELECT hash FROM src.books")
	} else {
		for _, hash := range hashes {
			if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO chosen VALUES(?)", hash); err != nil {
				return snap, err
			}
		}
	}
	if err != nil {
		return snap, err
	}
	sessions := "book_hash IN chosen"
	if full {
		sessions = "1"
	}
	scope := `(substr(record_id,1,5)='chat:' AND substr(record_id,6,40) IN chosen AND substr(record_id,46,1)=':')
 OR (substr(record_id,1,7)='inline:' AND substr(record_id,8,40) IN chosen AND substr(record_id,48,1)=':')`
	if full {
		scope = "1"
	}
	type table struct{ name, query string }
	tables := []table{
		{"books", `SELECT hash,json_object('book_hash',hash,'filename',json_extract(metadata,'$.filename')) AS metadata FROM src.books WHERE hash IN chosen`},
		{"reading_progress", "SELECT p.book_hash,p.page,p.updated_at,v.viewport FROM src.reading_progress p LEFT JOIN src.reading_viewports v USING(book_hash,page) WHERE p.book_hash IN chosen"},
		{"notes", "SELECT * FROM src.notes WHERE book_hash IN chosen"},
		{"annotations", "SELECT * FROM src.annotations WHERE book_hash IN chosen"},
		{"highlights", "SELECT * FROM src.highlights WHERE book_hash IN chosen"},
		{"chat_sessions", "SELECT * FROM src.chat_sessions WHERE " + sessions},
		{"chat_messages", "SELECT * FROM src.chat_messages WHERE session_key IN (SELECT key FROM main.chat_sessions)"},
		{"chat_states", "SELECT * FROM src.chat_states WHERE session_key IN (SELECT key FROM main.chat_sessions)"},
		{"inline_anchors", "SELECT * FROM src.inline_anchors WHERE session_key IN (SELECT key FROM main.chat_sessions)"},
		{"session_assets", "SELECT * FROM src.session_assets WHERE session_key IN (SELECT key FROM main.chat_sessions)"},
		{"assets", "SELECT * FROM src.assets WHERE hash IN (SELECT hash FROM main.session_assets)"},
		{"chat_rollbacks", "SELECT * FROM src.chat_rollbacks WHERE session_key IN (SELECT key FROM main.chat_sessions)"},
		{"chat_branches", "SELECT * FROM src.chat_branches WHERE session_key IN (SELECT key FROM main.chat_sessions) AND branch_key IN (SELECT key FROM main.chat_sessions)"},
	}
	versions := `SELECT change_id,device_id,origin_seq,entity,record_id,operation,changed_ms FROM src.record_versions WHERE
 (entity IN ('books','reading_progress') AND record_id IN chosen)
 OR (entity IN ('notes','annotations','highlights') AND substr(record_id,1,40) IN chosen AND substr(record_id,41,1)=':')
 OR (entity IN ('chat_sessions','chat_states','inline_anchors') AND (` + scope + `))
 OR (entity='chat_messages' AND record_id IN (SELECT id FROM main.chat_messages))
 OR (entity='assets' AND record_id IN (SELECT hash FROM main.assets))
 OR (entity='chat_rollbacks' AND record_id IN (SELECT id FROM main.chat_rollbacks))`
	if full {
		versions += ` OR (operation='delete' AND entity IN ('books','chat_messages','chat_rollbacks')) OR (entity='settings' AND record_id IN ('preferences:pdfReadingMode','prompts:sidebar','prompts:inline'))`
		if providers {
			versions += ` OR (entity='settings' AND record_id LIKE 'api:%')`
		}
	}
	tables = append(tables, table{"record_versions", versions})
	for _, t := range tables {
		if _, err = tx.ExecContext(ctx, "CREATE TABLE main."+t.name+" AS "+t.query); err != nil {
			return snap, fmt.Errorf("%s: %w", t.name, err)
		}
		var count int64
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM main."+t.name).Scan(&count); err != nil {
			return snap, err
		}
		snap.Counts[t.name] = count
	}
	var missing int
	if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT hash FROM main.session_assets EXCEPT SELECT hash FROM main.assets)").Scan(&missing); err != nil {
		return snap, err
	}
	if missing != 0 {
		return snap, fmt.Errorf("附件索引不完整")
	}
	if !full && snap.Counts["books"] == 0 {
		return snap, fmt.Errorf("所选 PDF 尚无阅读数据")
	}
	rows, err := tx.QueryContext(ctx, "SELECT hash,size FROM main.assets")
	if err != nil {
		return snap, err
	}
	defer rows.Close()
	for rows.Next() {
		var hash string
		var size int64
		if err = rows.Scan(&hash, &size); err != nil {
			return snap, err
		}
		snap.Assets[hash] = size
	}
	if err = rows.Err(); err != nil {
		return snap, err
	}
	return snap, tx.Commit()
}

func (s *Snapshot) readConfig(providers, prefs bool) error {
	for _, name := range []string{"data/providers.json", "config/preferences.json", PromptFile} {
		if name == "data/providers.json" && !providers {
			continue
		}
		data, err := os.ReadFile(filepath.Join(filepath.Dir(s.Dir), name))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if !json.Valid(data) {
			return fmt.Errorf("配置文件无效 %s", name)
		}
		if name == "config/preferences.json" && !prefs {
			var values map[string]string
			if err = json.Unmarshal(data, &values); err != nil {
				return err
			}
			const key = "hreader.pdfReadingMode"
			mode, ok := values[key]
			if !ok {
				continue
			}
			data, err = json.Marshal(map[string]string{key: mode})
			if err != nil {
				return err
			}
		}
		s.Files[name] = data
	}
	return nil
}

// ReadSyncFiles binds independent portable settings to the same version as
// the record manifest. The returned bytes stay in the local commit service.
func ReadSyncFiles(ctx context.Context, expected string) (string, map[string][]byte, error) {
	s, err := Current()
	if err != nil {
		return "", nil, err
	}
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return "", nil, err
	}
	defer conn.Close()
	version, files, _, err := readProfileVersion(ctx, s, conn)
	if err != nil {
		return "", nil, err
	}
	if version.String() != expected {
		return "", nil, ErrPreviewStale
	}
	return s.dir, files, nil
}
