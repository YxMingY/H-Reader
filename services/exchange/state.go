// Package exchange compares trusted business snapshots without writing either
// database. Archive validation and committing a confirmed plan are separate.
package exchange

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"hreader/services/config"
	"hreader/services/database"
)

type Key struct{ Entity, ID string }
type Record struct {
	Version database.Change
	Data    string // JSON, empty for tombstones
}

func (r Record) deleted() bool { return r.Version.Operation == "delete" }

type Message struct {
	ID, Data string
	Version  database.Change
}
type Rollback struct {
	Cutoff  int
	Tip     string
	Version database.Change
}
type History struct {
	Messages      []Message
	State, Anchor string
	Assets        []string
	Rollbacks     []Rollback
}
type Fork struct{ Session, First string }
type State struct {
	Records  map[Key]Record
	Chats    map[string]History
	Branches map[Fork]string
	Ignored  map[string][2]string
}

func NewState() State {
	return State{map[Key]Record{}, map[string]History{}, map[Fork]string{}, map[string][2]string{}}
}

func canonical(data string) (string, error) {
	var v any
	dec := json.NewDecoder(strings.NewReader(data))
	dec.UseNumber()
	if !json.Valid([]byte(data)) {
		return "", fmt.Errorf("无效的记录 JSON")
	}
	if err := dec.Decode(&v); err != nil {
		return "", err
	}
	b, err := json.Marshal(v)
	return string(b), err
}

// ReadSnapshot reads the schema-1 snapshot produced by database.SnapshotTo.
// The caller owns db and must validate external archives before this step.
func ReadSnapshot(ctx context.Context, db *sql.DB, files map[string][]byte) (State, error) {
	s := NewState()
	versions := map[Key]database.Change{}
	scan := func(q string, fn func(*sql.Rows) error) error {
		rows, err := db.QueryContext(ctx, q)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			if err := fn(rows); err != nil {
				return err
			}
		}
		return rows.Err()
	}
	err := scan("SELECT change_id,device_id,origin_seq,entity,record_id,operation,changed_ms FROM record_versions", func(rows *sql.Rows) error {
		var v database.Change
		if err := rows.Scan(&v.ID, &v.Device, &v.OriginSeq, &v.Entity, &v.Record, &v.Operation, &v.ChangedMS); err != nil {
			return err
		}
		k := Key{v.Entity, v.Record}
		versions[k] = v
		if v.Operation == "delete" {
			switch v.Entity {
			case "books", "reading_progress", "notes", "highlights", "annotations", "chat_sessions", "settings":
				s.Records[k] = Record{Version: v}
			}
		}
		return nil
	})
	if err != nil {
		return State{}, err
	}
	progressQuery := "SELECT book_hash,json_object('page',page,'updated_at',updated_at) FROM reading_progress"
	var hasViewport bool
	if err = db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_table_info('reading_progress') WHERE name='viewport')").Scan(&hasViewport); err != nil {
		return State{}, err
	}
	if hasViewport {
		progressQuery = `SELECT book_hash,CASE WHEN viewport IS NULL THEN json_object('page',page,'updated_at',updated_at)
   ELSE json_object('page',page,'updated_at',updated_at,'viewport',json(viewport)) END FROM reading_progress`
	}
	for entity, query := range map[string]string{
		"books":            "SELECT hash,metadata FROM books",
		"reading_progress": progressQuery,
		"notes":            "SELECT book_hash||':'||id,payload FROM notes",
		"highlights":       "SELECT book_hash||':'||id,payload FROM highlights",
		"annotations":      "SELECT book_hash||':'||id,payload FROM annotations",
		"chat_sessions":    "SELECT key,payload FROM chat_sessions",
	} {
		err = scan(query, func(rows *sql.Rows) error {
			var id, data string
			if err := rows.Scan(&id, &data); err != nil {
				return err
			}
			if entity == "reading_progress" {
				if _, err := ProgressViewport(data); err != nil {
					return err
				}
			}
			k := Key{entity, id}
			v, ok := versions[k]
			if !ok || v.Operation == "delete" {
				return fmt.Errorf("缺失有效版本 %s/%s", entity, id)
			}
			norm, err := canonical(data)
			if err != nil {
				return err
			}
			s.Records[k] = Record{v, norm}
			if entity == "chat_sessions" {
				s.Chats[id] = History{}
			}
			return nil
		})
		if err != nil {
			return State{}, err
		}
	}
	// Each row belongs to one session. Populate its slices directly so
	// large histories are linear in the number of messages.
	load := func(query string, read func(*sql.Rows) (string, func(*History), error)) error {
		return scan(query, func(rows *sql.Rows) error {
			key, apply, err := read(rows)
			if err != nil {
				return err
			}
			h, ok := s.Chats[key]
			if !ok {
				return fmt.Errorf("缺少关联会话 %s", key)
			}
			apply(&h)
			s.Chats[key] = h
			return nil
		})
	}
	err = load("SELECT session_key,id,payload FROM chat_messages ORDER BY session_key,position", func(rows *sql.Rows) (string, func(*History), error) {
		var key string
		var m Message
		if err := rows.Scan(&key, &m.ID, &m.Data); err != nil {
			return "", nil, err
		}
		data, err := canonical(m.Data)
		if err != nil {
			return "", nil, err
		}
		m.Data = data
		m.Version = versions[Key{"chat_messages", m.ID}]
		if m.Version.ID == "" {
			return "", nil, fmt.Errorf("缺少消息版本 %s", m.ID)
		}
		return key, func(h *History) { h.Messages = append(h.Messages, m) }, nil
	})
	if err != nil {
		return State{}, err
	}
	for _, part := range []struct {
		query string
		apply func(*History, string)
	}{
		{"SELECT session_key,payload FROM chat_states", func(h *History, v string) { h.State = v }},
		{"SELECT session_key,payload FROM inline_anchors", func(h *History, v string) { h.Anchor = v }},
		{"SELECT session_key,hash FROM session_assets ORDER BY hash", func(h *History, v string) { h.Assets = append(h.Assets, v) }},
	} {
		err = load(part.query, func(rows *sql.Rows) (string, func(*History), error) {
			var k, v string
			err := rows.Scan(&k, &v)
			return k, func(h *History) { part.apply(h, v) }, err
		})
		if err != nil {
			return State{}, err
		}
	}
	err = load("SELECT session_key,id,cutoff,old_tip FROM chat_rollbacks ORDER BY id", func(rows *sql.Rows) (string, func(*History), error) {
		var k, id string
		var r Rollback
		if err := rows.Scan(&k, &id, &r.Cutoff, &r.Tip); err != nil {
			return "", nil, err
		}
		r.Version = versions[Key{"chat_rollbacks", id}]
		if r.Version.ID == "" || r.Cutoff < 0 {
			return "", nil, fmt.Errorf("无效的撤回记录 %s", id)
		}
		return k, func(h *History) { h.Rollbacks = append(h.Rollbacks, r) }, nil
	})
	if err != nil {
		return State{}, err
	}
	err = scan("SELECT session_key,fork_id,branch_key FROM chat_branches", func(rows *sql.Rows) error {
		var f Fork
		var target string
		if err := rows.Scan(&f.Session, &f.First, &target); err != nil {
			return err
		}
		s.Branches[f] = target
		return nil
	})
	if err != nil {
		return State{}, err
	}
	put := func(id string, value any) {
		k := Key{"settings", id}
		v := versions[k]
		v.Entity, v.Record = "settings", id
		b, _ := json.Marshal(value)
		s.Records[k] = Record{v, string(b)}
	}
	if data := files["data/providers.json"]; len(data) > 0 {
		var api config.APISettings
		if err := json.Unmarshal(data, &api); err != nil {
			return State{}, err
		}
		for _, p := range api.Profiles {
			put("api:key:"+p.ID, p.APIKey)
			p.APIKey = ""
			put("api:profile:"+p.ID, p)
		}
		put("api:inline", api.Inline)
		put("api:sidebar", api.Sidebar)
		for key, selection := range api.Preferences {
			put(config.PreferencePrefix+key, selection)
		}
	}
	if data, ok := files[database.PromptFile]; ok {
		var prompts config.PromptSettings
		if err := json.Unmarshal(data, &prompts); err != nil {
			return State{}, err
		}
		if err := prompts.Validate(); err != nil {
			return State{}, err
		}
		for name, value := range prompts.Entries() {
			put("prompts:"+name, value)
		}
	}
	if data := files["config/preferences.json"]; len(data) > 0 {
		var prefs map[string]string
		if err := json.Unmarshal(data, &prefs); err != nil {
			return State{}, err
		}
		if mode, ok := prefs["hreader.pdfReadingMode"]; ok {
			put("preferences:pdfReadingMode", mode)
		}
	}
	return s, nil
}

// ProgressViewport returns an empty string for legacy page-only records.
func ProgressViewport(data string) (string, error) {
	var p struct{ Viewport json.RawMessage }
	if err := json.Unmarshal([]byte(data), &p); err != nil {
		return "", err
	}
	if p.Viewport != nil && !database.ValidViewport(string(p.Viewport)) {
		return "", fmt.Errorf("无效的阅读位置")
	}
	return string(p.Viewport), nil
}
