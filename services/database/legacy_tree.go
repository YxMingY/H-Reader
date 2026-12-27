package database

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
)

// MigrateConversationTrees runs once per imported legacy history, not once per
// profile: a later restore may introduce another old snapshot. Resolve the
// complete fork family before touching rows. Missing parents remain standalone.
func MigrateConversationTrees(hash string) error {
	return runBusiness(func(store *Store, tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT s.key, coalesce(p.key,''), coalesce(json_extract(s.payload,'$.treeVersion'),0)
    FROM chat_sessions s LEFT JOIN chat_branches b ON b.branch_key=s.key
    LEFT JOIN chat_sessions p ON p.key=b.session_key AND p.book_hash IS s.book_hash AND p.inline=0
    WHERE s.inline=0 AND s.book_hash IS ? ORDER BY s.key`, Session{Book: hash}.book())
		if err != nil {
			return err
		}
		parents := map[string]string{}
		legacy := map[string]bool{}
		for rows.Next() {
			var key, parent string
			var version int
			if err = rows.Scan(&key, &parent, &version); err != nil {
				rows.Close()
				return err
			}
			parents[key] = parent
			legacy[key] = version == 0
		}
		if err = rows.Close(); err != nil {
			return err
		}
		if err = rows.Err(); err != nil {
			return err
		}
		families := map[string][]string{}
		for k, parent := range parents {
			if parent == "" {
				if legacy[k] && families[k] == nil {
					families[k] = []string{}
				}
				continue
			}
			root := parent
			for n := 0; parents[root] != ""; n++ {
				if n >= len(parents) {
					return errors.New("旧会话分支存在循环，未执行迁移")
				}
				root = parents[root]
			}
			families[root] = append(families[root], k)
		}
		for root, children := range families {
			sort.Strings(children)
			if err = migrateFamily(tx, store, hash, root, children); err != nil {
				return fmt.Errorf("迁移会话 %s: %w", root, err)
			}
		}
		return nil
	})
}

func migrateFamily(tx *sql.Tx, store *Store, hash, root string, children []string) error {
	var header document
	var combined []json.RawMessage
	seen := map[string]bool{}
	var live int
	var rootID string
	for _, key := range append([]string{root}, children...) {
		var id string
		var raw []byte
		if err := tx.QueryRow(`SELECT id,payload FROM chat_sessions WHERE key=?`, key).Scan(&id, &raw); err != nil {
			return err
		}
		if key == root {
			rootID = id
		}
		var doc document
		if err := json.Unmarshal(raw, &doc); err != nil {
			return err
		}
		// Keep typed asset references intact, matching exchange snapshots.
		var messages []byte
		if err := tx.QueryRow(`SELECT json_group_array(json(payload)) FROM
    (SELECT payload FROM chat_messages WHERE session_key=? ORDER BY position)`, key).Scan(&messages); err != nil {
			return err
		}
		doc["messages"] = messages
		src, err := json.Marshal(doc)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(`INSERT OR IGNORE INTO legacy_chat_archive(key,original)
    SELECT ?,json_object('session',json(?),'state',(SELECT payload FROM chat_states WHERE session_key=?),
      'withdrawals',(SELECT json_group_array(json_object('id',id,'cutoff',cutoff,'tip',old_tip)) FROM chat_rollbacks WHERE session_key=?),
      'pins',(SELECT json_group_array(json(payload)) FROM annotations WHERE book_hash=? AND json_extract(payload,'$.sessionId')=?),
      'parent',(SELECT session_key FROM chat_branches WHERE branch_key=?),
      'fork',(SELECT fork_id FROM chat_branches WHERE branch_key=?))`, key, string(src), key, key, hash, id, key, key); err != nil {
			return err
		}
		if _, err = tx.Exec("DELETE FROM chat_rollbacks WHERE session_key=?", key); err != nil {
			return err
		}
		var state string
		if err := tx.QueryRow("SELECT coalesce((SELECT payload FROM chat_states WHERE session_key=?),'')", key).Scan(&state); err != nil {
			return err
		}
		upgraded, err := UpgradeTreeWithState(root, src, state)
		if err != nil {
			return err
		}
		if err = json.Unmarshal(upgraded, &doc); err != nil {
			return err
		}
		if key == root {
			header = doc
		}
		var path []json.RawMessage
		if err = json.Unmarshal(doc["messages"], &path); err != nil {
			return err
		}
		nodeIDs := make([]string, len(path))
		for i, msg := range path {
			var r treeRow
			if err = json.Unmarshal(msg, &r); err != nil {
				return err
			}
			if r.NodeID == "" {
				return errors.New("旧分支缺少轮次")
			}
			nodeIDs[i] = r.NodeID
			identity := TreeMessageID(root, r.NodeID, r.Role)
			if !seen[identity] {
				seen[identity] = true
				combined = append(combined, msg)
				if !r.Deleted {
					live++
				}
			}
		}
		if hash != "" {
			ids, err := json.Marshal(nodeIDs)
			if err != nil {
				return err
			}
			if _, err = tx.Exec(`UPDATE annotations SET payload=json_set(payload,'$.sessionId',?,
     '$.nodeId',coalesce(nullif(json_extract(payload,'$.nodeId'),''),json_extract(?, '$['||max(0,cast(coalesce(json_extract(payload,'$.messageIndex'),0) AS INTEGER))||']'), ''))
     WHERE book_hash=? AND json_extract(payload,'$.sessionId')=?`, rootID, string(ids), hash, id); err != nil {
				return err
			}
		}
		if key != root {
			if _, err = tx.Exec("INSERT OR IGNORE INTO session_assets SELECT ?,hash FROM session_assets WHERE session_key=?", root, key); err != nil {
				return err
			}
		}
	}
	if string(header["stateTip"]) == `""` {
		if _, err := tx.Exec("DELETE FROM chat_states WHERE session_key=?", root); err != nil {
			return err
		}
		delete(header, "stateTip")
	}
	delete(header, "messages")
	header["message_count"], _ = json.Marshal(live)
	data, err := json.Marshal(header)
	if err != nil {
		return err
	}
	if err = saveTreeMessages(tx, root, combined, assetSet{store.dir, tx, map[string]bool{}}); err != nil {
		return err
	}
	if _, err = tx.Exec("UPDATE chat_sessions SET payload=? WHERE key=?", string(data), root); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM chat_branches WHERE branch_key=?", root); err != nil {
		return err
	}
	for _, key := range children {
		if _, err = tx.Exec("DELETE FROM chat_branches WHERE branch_key=?", key); err != nil {
			return err
		}
		if _, err = tx.Exec("DELETE FROM chat_sessions WHERE key=?", key); err != nil {
			return err
		}
	}
	return nil
}
