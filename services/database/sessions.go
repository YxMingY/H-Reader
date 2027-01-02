package database

import (
	"database/sql"
	"encoding/json"
	"errors"
)

type Session struct {
	Book   string
	Inline bool
	ID     string
}

func (s Session) key() string {
	if s.Inline {
		return "inline:" + s.Book + ":" + s.ID
	}
	return "chat:" + s.Book + ":" + s.ID
}

func (s Session) book() any {
	if s.Book == "" {
		return nil
	}
	return s.Book
}

func (s Session) Save(value any) error {
	return s.SaveWithPins(value, nil, nil)
}

// SaveWithPins also commits the pin edits belonging to a rollback or retry.
func (s Session) SaveWithPins(value any, from *int, pins any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return runBusiness(func(store *Store, tx *sql.Tx) error {
		if err := s.save(store, tx, data, false); err != nil {
			return err
		}
		if from != nil || pins != nil {
			return applyPins(tx, s.Book, s.ID, from, pins)
		}
		return nil
	})
}

type document map[string]json.RawMessage

func (s Session) save(store *Store, tx *sql.Tx, data []byte, importing bool) error {
	var doc document
	if err := json.Unmarshal(data, &doc); err != nil {
		return err
	}
	var id, updated, state string
	idKey := "session_id"
	if s.Inline {
		idKey = "id"
	}
	if json.Unmarshal(doc[idKey], &id) != nil || id == "" || id != s.ID {
		return errors.New("会话 ID 不一致")
	}
	if raw := doc["updated_at"]; raw != nil {
		if err := json.Unmarshal(raw, &updated); err != nil {
			return err
		}
	}
	if s.Book != "" {
		if err := ensureBook(tx, s.Book); err != nil {
			return err
		}
	}
	var messages []json.RawMessage
	if raw := doc["messages"]; raw != nil {
		if err := json.Unmarshal(raw, &messages); err != nil {
			return err
		}
	}
	if raw := doc["llm_state_json"]; raw != nil {
		if err := json.Unmarshal(raw, &state); err != nil {
			return err
		}
	}
	anchor := doc["anchor"]
	if s.Inline {
		delete(doc, "anchor")
	}
	for _, k := range []string{"book_path", "messages", "llm_state_json"} {
		delete(doc, k)
	}
	header, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	key := s.key()
	q := `INSERT INTO chat_sessions VALUES(?,?,?,?,?,?)`
	if !importing {
		q += ` ON CONFLICT(key) DO UPDATE SET updated_at=excluded.updated_at,payload=excluded.payload WHERE payload<>excluded.payload`
	}
	if _, err = tx.Exec(q, key, s.book(), s.Inline, id, updated, string(header)); err != nil {
		return err
	}
	if s.Inline {
		if len(anchor) == 0 {
			return errors.New("缺少原地问锚点")
		}
		if _, err = tx.Exec(`INSERT INTO inline_anchors VALUES(?,?) ON CONFLICT(session_key) DO UPDATE SET payload=excluded.payload WHERE payload<>excluded.payload`, key, string(anchor)); err != nil {
			return err
		}
	}
	assets := assetSet{store.dir, tx, map[string]bool{}}
	if string(doc["treeVersion"]) == "1" && !s.Inline {
		err = saveTreeMessages(tx, key, messages, assets)
	} else {
		err = saveMessages(tx, key, messages, assets, importing)
	}
	if err != nil {
		return err
	}
	if state == "" {
		if _, err = tx.Exec("DELETE FROM chat_states WHERE session_key=?", key); err != nil {
			return err
		}
	} else {
		if importing {
			state, err = migrateState(state)
			if err != nil {
				return err
			}
		}
		b, err := assets.transform([]byte(state), false)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(`INSERT INTO chat_states VALUES(?,?) ON CONFLICT(session_key) DO UPDATE SET payload=excluded.payload WHERE payload<>excluded.payload`, key, string(b)); err != nil {
			return err
		}
	}
	if _, err = tx.Exec("DELETE FROM session_assets WHERE session_key=?", key); err != nil {
		return err
	}
	for h := range assets.hashes {
		if _, err = tx.Exec("INSERT INTO session_assets VALUES(?,?)", key, h); err != nil {
			return err
		}
	}
	return nil
}

func (s Session) Load(out any) error {
	return runBusiness(func(store *Store, tx *sql.Tx) error {
		var header []byte
		key := s.key()
		if err := tx.QueryRow("SELECT payload FROM chat_sessions WHERE key=?", key).Scan(&header); err != nil {
			return missing(err)
		}
		var doc document
		if err := json.Unmarshal(header, &doc); err != nil {
			return err
		}
		if s.Inline {
			var anchor []byte
			if err := tx.QueryRow("SELECT payload FROM inline_anchors WHERE session_key=?", key).Scan(&anchor); err != nil {
				return err
			}
			doc["anchor"] = anchor
		}
		a := assetSet{dir: store.dir}
		messages, err := loadMessages(tx, key, a)
		if err != nil {
			return err
		}
		doc["messages"], err = json.Marshal(messages)
		if err != nil {
			return err
		}
		var state []byte
		err = tx.QueryRow("SELECT payload FROM chat_states WHERE session_key=?", key).Scan(&state)
		if err == nil {
			restored, err := a.transform(state, true)
			if err != nil {
				return err
			}
			doc["llm_state_json"], err = json.Marshal(string(restored))
			if err != nil {
				return err
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		b, err := json.Marshal(doc)
		if err != nil {
			return err
		}
		return json.Unmarshal(b, out)
	})
}

// Headers reads only summaries or anchors, without loading histories or images.
func Headers[T any](hash string, inline bool) ([]T, error) {
	store, err := Current()
	if err != nil {
		return nil, err
	}
	query := `WITH branches AS (
 SELECT branch_key, row_number() OVER (PARTITION BY session_key ORDER BY branch_key) AS number
 FROM chat_branches
 )
 SELECT CASE WHEN b.number IS NULL THEN s.payload ELSE json_set(s.payload,'$.branchNumber',b.number) END
 FROM chat_sessions s LEFT JOIN branches b ON b.branch_key=s.key
 WHERE s.book_hash IS ? AND s.inline=0 ORDER BY s.updated_at DESC,s.rowid`
	if inline {
		query = `SELECT json_object('id',s.id,'anchor',json(a.payload),
 'questions',(SELECT json_group_array(json_extract(payload,'$.content') ORDER BY position)
 FROM chat_messages WHERE session_key=s.key AND json_extract(payload,'$.role')='user'
 AND NOT coalesce(json_extract(payload,'$.deleted'),0))) FROM chat_sessions s JOIN inline_anchors a ON s.key=a.session_key WHERE s.book_hash IS ? AND inline=1 ORDER BY s.id`
	}
	rows, err := store.db.Query(query, Session{Book: hash}.book())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []T{}
	for rows.Next() {
		var item T
		var raw []byte
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &item); err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

func (s Session) Delete() error {
	return runBusiness(func(_ *Store, tx *sql.Tx) error {
		if s.Inline {
			_, err := tx.Exec(`UPDATE notes SET payload=json_remove(payload,'$.inlineConversationId') WHERE book_hash=? AND json_extract(payload,'$.inlineConversationId')=?`, s.Book, s.ID)
			if err != nil {
				return err
			}
		}
		_, err := tx.Exec("DELETE FROM chat_sessions WHERE key=?", s.key())
		return err
	})
}
