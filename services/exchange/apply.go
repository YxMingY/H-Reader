package exchange

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"hreader/services/config"
	"hreader/services/database"
)

type writer struct {
	tx         *sql.Tx
	device     string
	now, seq   int64
	plan       Plan
	allowLocal bool
}

// Incoming versions keep their identity. A materialized branch, explicit
// choice or restore gets a new local operation instead.
func (w *writer) version(k Key, v database.Change, derived bool, route string) error {
	if !derived && v.ID != "" && v.Device != "" && v.OriginSeq > 0 {
		var entity, id string
		var current bool
		err := w.tx.QueryRow("SELECT entity,record_id,revision=(SELECT max(revision) FROM change_log WHERE entity=? AND record_id=?) FROM change_log WHERE change_id=?", k.Entity, k.ID, v.ID).Scan(&entity, &id, &current)
		if err == nil {
			if entity != k.Entity || id != k.ID {
				return fmt.Errorf("变更 ID 冲突")
			}
			if current {
				return nil
			}
			// A newer conversation suffix can restore a previously deleted parent.
			derived = true
		}
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if v.Device == w.device && !w.allowLocal {
			derived = true
		}
	}
	if derived || v.ID == "" || v.Device == "" || v.OriginSeq < 1 {
		w.seq++
		v.Device = w.device
		v.ID = uuid.NewString()
		v.OriginSeq = w.seq
		if derived {
			v.ChangedMS = w.now
		}
	}
	if v.Operation == "" {
		v.Operation = "update"
	}
	if _, err := w.tx.Exec("INSERT OR IGNORE INTO devices VALUES(?,0)", v.Device); err != nil {
		return err
	}
	_, err := w.tx.Exec(`INSERT INTO change_log(change_id,device_id,origin_seq,entity,record_id,operation,changed_ms,revision,route_key)
 VALUES(?,?,?,?,?,?,?,1+coalesce((SELECT max(revision) FROM change_log WHERE entity=? AND record_id=?),0),?)`, v.ID, v.Device, v.OriginSeq, k.Entity, k.ID, v.Operation, v.ChangedMS, k.Entity, k.ID, route)
	return err
}

func (w *writer) record(k Key) error {
	r := w.plan.Result.Records[k]
	del := r.Version.Operation == "delete"
	hash, id, _ := strings.Cut(k.ID, ":")
	var err error
	switch k.Entity {
	case "books":
		if del {
			_, err = w.tx.Exec("DELETE FROM books WHERE hash=?", k.ID)
		} else {
			_, err = w.tx.Exec("INSERT INTO books VALUES(?,?) ON CONFLICT(hash) DO UPDATE SET metadata=excluded.metadata", k.ID, r.Data)
		}
	case "reading_progress":
		if _, err = w.tx.Exec("DELETE FROM reading_viewports WHERE book_hash=?", k.ID); err != nil {
			return err
		}
		if del {
			_, err = w.tx.Exec("DELETE FROM reading_progress WHERE book_hash=?", k.ID)
		} else {
			_, err = w.tx.Exec(`INSERT INTO reading_progress VALUES(?,json_extract(?,'$.page'),json_extract(?,'$.updated_at')) ON CONFLICT(book_hash) DO UPDATE SET page=excluded.page,updated_at=excluded.updated_at`, k.ID, r.Data, r.Data)
			if err != nil {
				return err
			}
			viewport, e := ProgressViewport(r.Data)
			if e != nil {
				return e
			}
			if viewport != "" {
				_, err = w.tx.Exec("INSERT INTO reading_viewports VALUES(?,json_extract(?,'$.page'),?)", k.ID, r.Data, viewport)
			}
		}
	case "notes", "annotations", "highlights":
		if del {
			_, err = w.tx.Exec("DELETE FROM "+k.Entity+" WHERE book_hash=? AND id=?", hash, id)
		} else {
			_, err = w.tx.Exec("INSERT OR REPLACE INTO "+k.Entity+" VALUES(?,?,?)", hash, id, r.Data)
		}
	case "settings":
		if del {
			_, err = w.tx.Exec("DELETE FROM settings WHERE id=?", k.ID)
		} else {
			sum := sha256.Sum256([]byte(r.Data))
			_, err = w.tx.Exec("INSERT OR REPLACE INTO settings VALUES(?,?)", k.ID, sum[:])
		}
	case "chat_sessions":
		err = w.chat(k, r)
	default:
		return fmt.Errorf("不支持的记录类别")
	}
	if err != nil {
		return err
	}
	return w.version(k, r.Version, w.plan.Derived[k], "")
}

func (w *writer) chat(k Key, r Record) error {
	if _, err := w.tx.Exec("DELETE FROM chat_sessions WHERE key=?", k.ID); err != nil {
		return err
	}
	if _, err := w.tx.Exec("DELETE FROM chat_rollbacks WHERE session_key=?", k.ID); err != nil {
		return err
	}
	if r.Version.Operation == "delete" {
		return nil
	}
	kind, rest, _ := strings.Cut(k.ID, ":")
	hash, id, _ := strings.Cut(rest, ":")
	_, err := w.tx.Exec(`INSERT INTO chat_sessions VALUES(?,nullif(?,''),?,?,coalesce(json_extract(?,'$.updated_at'),''),?)`, k.ID, hash, kind == "inline", id, r.Data, r.Data)
	if err != nil {
		return err
	}
	h := w.plan.Result.Chats[k.ID]
	// A recomputed count or invalidated cache changes the header, not the
	// identities of the common prefix or the incoming immutable rows.
	derived := w.plan.Derived[k] && (!isTree(r) || !w.allowLocal)
	for i, msg := range h.Messages {
		if _, err = w.tx.Exec("INSERT INTO chat_messages VALUES(?,?,?,?)", msg.ID, k.ID, i, msg.Data); err != nil {
			return err
		}
		if err = w.version(Key{Entity: "chat_messages", ID: msg.ID}, msg.Version, derived, k.ID); err != nil {
			return err
		}
	}
	for _, rb := range h.Rollbacks {
		id := rb.Version.Record
		if _, err = w.tx.Exec("INSERT INTO chat_rollbacks VALUES(?,?,?,?)", id, k.ID, rb.Cutoff, rb.Tip); err != nil {
			return err
		}
		if err = w.version(Key{Entity: "chat_rollbacks", ID: id}, rb.Version, derived, k.ID); err != nil {
			return err
		}
	}
	for table, data := range map[string]string{"chat_states": h.State, "inline_anchors": h.Anchor} {
		if data == "" {
			continue
		}
		if _, err = w.tx.Exec("INSERT INTO "+table+" VALUES(?,?)", k.ID, data); err != nil {
			return err
		}
	}
	for _, hash := range h.Assets {
		if _, err = w.tx.Exec("INSERT INTO session_assets VALUES(?,?)", k.ID, hash); err != nil {
			return err
		}
	}
	return nil
}

// WritePlan applies a complete or scoped merge within a caller-owned transaction.
// The caller validates the input and protects the snapshot version before writing.
func WritePlan(tx *sql.Tx, device string, p Plan, assets map[string]int64) error {
	return writePlan(tx, device, p, assets, nil, true)
}

// WriteScopedPlan updates branch and history decisions only for the sessions
// in the supplied comparison scope.
func WriteScopedPlan(tx *sql.Tx, device string, p Plan, assets map[string]int64, sessions []string) error {
	return writePlan(tx, device, p, assets, sessions, false)
}

func writePlan(tx *sql.Tx, device string, p Plan, assets map[string]int64, sessions []string, reset bool) error {
	w := writer{tx: tx, device: device, now: time.Now().UnixMilli(), plan: p, allowLocal: !reset}
	if err := tx.QueryRow("SELECT coalesce(max(origin_seq),0) FROM change_log WHERE device_id=?", device).Scan(&w.seq); err != nil {
		return err
	}
	for hash, size := range assets {
		if _, err := tx.Exec("INSERT OR IGNORE INTO assets VALUES(?,?)", hash, size); err != nil {
			return err
		}
	}
	// Explicit Key choices can share one allocated operation across peers.
	// Reserve its sequence before materializing any other derived records.
	keys := slices.Concat(p.Added, p.Updated, p.Deleted)
	if w.allowLocal {
		for _, key := range keys {
			v := p.Result.Records[key].Version
			if v.Device == device && !p.Derived[key] {
				w.seq = max(w.seq, v.OriginSeq)
			}
		}
	}
	// Insert parents first and remove them last.
	for _, group := range []int{0, 1, 2} {
		for _, k := range keys {
			phase := 1
			if k.Entity == "books" {
				phase = 0
				if p.Result.Records[k].Version.Operation == "delete" {
					phase = 2
				}
			}
			if group != phase {
				continue
			}
			if err := w.record(k); err != nil {
				return fmt.Errorf("写入 %s 失败: %w", k.Entity, err)
			}
		}
	}
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS ignored_histories(session_key TEXT PRIMARY KEY,local_hash TEXT,other_hash TEXT)`); err != nil {
		return err
	}
	if reset {
		if _, err := tx.Exec("DELETE FROM chat_branches; DELETE FROM ignored_histories"); err != nil {
			return err
		}
	}
	for _, key := range sessions {
		if _, err := tx.Exec("DELETE FROM chat_branches WHERE session_key=?", key); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM ignored_histories WHERE session_key=?", key); err != nil {
			return err
		}
	}
	for f, target := range p.Result.Branches {
		if _, ok := p.Result.Chats[f.Session]; !ok {
			continue
		}
		if _, ok := p.Result.Chats[target]; !ok {
			continue
		}
		if _, err := tx.Exec("INSERT INTO chat_branches VALUES(?,?,?)", f.Session, f.First, target); err != nil {
			return err
		}
	}
	for key, pair := range p.Result.Ignored {
		if _, err := tx.Exec("INSERT INTO ignored_histories VALUES(?,?,?)", key, pair[0], pair[1]); err != nil {
			return err
		}
	}
	return nil
}

// SettingsFiles renders changes to portable settings using the local files
// for values outside the plan's scope.
func SettingsFiles(p Plan, local, other map[string][]byte, preferences bool) (map[string][]byte, error) {
	files := map[string][]byte{}
	apiChanged, modeChanged := false, false
	var promptChanges []Key
	for _, k := range slices.Concat(p.Added, p.Updated, p.Deleted) {
		if k.Entity != "settings" {
			continue
		}
		if strings.HasPrefix(k.ID, "api:") {
			apiChanged = true
		} else if config.IsPromptID(k.ID) {
			promptChanges = append(promptChanges, k)
		} else {
			modeChanged = true
		}
	}
	if apiChanged {
		api := config.APISettings{Version: 2, Profiles: []config.APIProfile{}}
		// Legacy sync snapshots omit model preferences. Only explicit deletes remove them.
		if data := local["data/providers.json"]; len(data) > 0 {
			var previous config.APISettings
			if err := json.Unmarshal(data, &previous); err != nil {
				return nil, err
			}
			api.Preferences = previous.Preferences
		}
		for k, r := range p.Result.Records {
			if k.Entity != "settings" {
				continue
			}
			if key, found := strings.CutPrefix(k.ID, config.PreferencePrefix); found {
				if r.deleted() {
					delete(api.Preferences, key)
					continue
				}
				var sel config.APISelection
				if err := json.Unmarshal([]byte(r.Data), &sel); err != nil {
					return nil, err
				}
				if api.Preferences == nil {
					api.Preferences = make(map[string]config.APISelection)
				}
				api.Preferences[key] = sel
				continue
			}
			if r.Data == "" {
				continue
			}
			var err error
			switch k.ID {
			case "api:sidebar":
				err = json.Unmarshal([]byte(r.Data), &api.Sidebar)
			case "api:inline":
				err = json.Unmarshal([]byte(r.Data), &api.Inline)
			default:
				if !strings.HasPrefix(k.ID, "api:profile:") {
					continue
				}
				var profile config.APIProfile
				if err = json.Unmarshal([]byte(r.Data), &profile); err != nil {
					return nil, err
				}
				key := p.Result.Records[Key{Entity: "settings", ID: "api:key:" + profile.ID}]
				err = json.Unmarshal([]byte(key.Data), &profile.APIKey)
				api.Profiles = append(api.Profiles, profile)
			}
			if err != nil {
				return nil, err
			}
		}
		slices.SortFunc(api.Profiles, func(a, b config.APIProfile) int { return strings.Compare(a.ID, b.ID) })
		files["data/providers.json"], _ = json.Marshal(api)
	}
	if len(promptChanges) > 0 {
		prompts := config.PromptSettings{Version: 1}
		if data := local[database.PromptFile]; len(data) > 0 {
			if err := json.Unmarshal(data, &prompts); err != nil {
				return nil, err
			}
		}
		for _, k := range promptChanges {
			var value string
			if raw := p.Result.Records[k].Data; raw != "" {
				if err := json.Unmarshal([]byte(raw), &value); err != nil {
					return nil, err
				}
			}
			if k.ID == config.SidebarPromptID {
				prompts.Sidebar = value
			} else {
				prompts.Inline = value
			}
		}
		if err := prompts.Validate(); err != nil {
			return nil, err
		}
		files[database.PromptFile], _ = json.Marshal(prompts)
	}
	const path = "config/preferences.json"
	if modeChanged || preferences {
		prefs := map[string]string{}
		if b := local[path]; len(b) > 0 {
			if err := json.Unmarshal(b, &prefs); err != nil {
				return nil, err
			}
		}
		if prefs == nil {
			prefs = map[string]string{}
		}
		if preferences {
			var incoming map[string]string
			if err := json.Unmarshal(other[path], &incoming); err != nil {
				return nil, err
			}
			for key, value := range incoming {
				if key != "hreader.pdfReadingMode" && key != config.LegacySidebarPrompt && key != config.LegacyInlinePrompt {
					prefs[key] = value
				}
			}
		}
		r := p.Result.Records[Key{Entity: "settings", ID: "preferences:pdfReadingMode"}]
		if r.Data == "" {
			delete(prefs, "hreader.pdfReadingMode")
		} else {
			var mode string
			if err := json.Unmarshal([]byte(r.Data), &mode); err != nil {
				return nil, err
			}
			prefs["hreader.pdfReadingMode"] = mode
		}
		files[path], _ = json.Marshal(prefs)
	}
	return files, nil
}
