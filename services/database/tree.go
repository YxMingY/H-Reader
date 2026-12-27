package database

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/uuid"
)

// Version 10 fences off old binaries: a positional rollback cannot safely
// operate on a tree. The flat row order is only a serialization detail.
func upgradeTreeSchema(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE INDEX IF NOT EXISTS chat_node ON chat_messages(session_key,json_extract(payload,'$.nodeId'));
 CREATE INDEX IF NOT EXISTS chat_parent ON chat_messages(session_key,json_extract(payload,'$.parentId'));
 CREATE TABLE IF NOT EXISTS legacy_chat_archive (key TEXT NOT NULL, original TEXT NOT NULL, PRIMARY KEY(key,original)) WITHOUT ROWID;
 PRAGMA user_version=10;`)
	return err
}

func TreeMessageID(key, nodeID, role string) string {
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte("hreader-tree\x00"+key+"\x00"+nodeID+"\x00"+role)).String()
}

type treeRow struct {
	NodeID   string `json:"nodeId"`
	ParentID string `json:"parentId"`
	Role     string `json:"role"`
	Deleted  bool   `json:"deleted"`
}

// UpgradeTree is also used for old archive imports. Include both halves of
// each turn in the identity: two independent answers to the same question
// must survive as siblings. Canonical JSON ignores serialization key order.
func UpgradeTree(key string, data []byte) ([]byte, error) {
	return UpgradeTreeWithState(key, data, "")
}

func UpgradeTreeWithState(key string, data []byte, state string) ([]byte, error) {
	var doc document
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if doc == nil {
		return nil, fmt.Errorf("无效的会话")
	}
	if version := doc["treeVersion"]; version != nil && string(version) != "0" {
		if string(version) != "1" {
			return nil, fmt.Errorf("不支持的会话树版本")
		}
		return data, nil
	}
	var messages []map[string]any
	if raw := doc["messages"]; raw != nil {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&messages); err != nil {
			return nil, err
		}
	}
	for i, m := range messages {
		if m == nil {
			return nil, fmt.Errorf("会话消息为空")
		}
		if m["role"] == nil || m["role"] == "" {
			m["role"] = "user"
			if i%2 == 1 {
				m["role"] = "assistant"
			}
		}
	}
	parent := ""
	for i := 0; i < len(messages); {
		end := i + 1
		if messages[i]["role"] == "user" && end < len(messages) && messages[end]["role"] == "assistant" {
			end++
		}
		raw, err := json.Marshal(messages[i:end])
		if err != nil {
			return nil, err
		}
		id := fmt.Sprintf("%x", sha256.Sum256(append([]byte(key+"\x00"+parent+"\x00"), raw...)))
		for _, m := range messages[i:end] {
			m["nodeId"] = id
			if parent != "" {
				m["parentId"] = parent
			} else {
				delete(m, "parentId")
			}
		}
		parent = id
		i = end
	}
	preserveLegacyTurns(messages, state)
	doc["treeVersion"] = json.RawMessage("1")
	doc["stateTip"], _ = json.Marshal(parent)
	doc["messages"], _ = json.Marshal(messages)
	return json.Marshal(doc)
}

// Existing row IDs are not positions. Save a new suffix without rewriting
// old rows; only replace the serialization if a merge reordered it.
func saveTreeMessages(tx *sql.Tx, key string, messages []json.RawMessage, a assetSet) error {
	rows, err := tx.Query(`SELECT id, json_extract(payload,'$.nodeId') IS NOT NULL,
        coalesce(json_extract(payload,'$.deleted'),0) FROM chat_messages WHERE session_key=? ORDER BY position`, key)
	if err != nil {
		return err
	}
	var old []string
	existing := map[string]bool{}
	for rows.Next() {
		var id string
		var native, deleted bool
		if err := rows.Scan(&id, &native, &deleted); err != nil {
			rows.Close()
			return err
		}
		old = append(old, id)
		if native {
			existing[id] = deleted
		}
	}
	if err = rows.Close(); err != nil {
		return err
	}
	if err = rows.Err(); err != nil {
		return err
	}
	ids := make([]string, len(messages))
	shared := 0
	for i, msg := range messages {
		var r treeRow
		if json.Unmarshal(msg, &r) != nil || r.NodeID == "" {
			return fmt.Errorf("缺少会话节点标识：%d", i)
		}
		ids[i] = TreeMessageID(key, r.NodeID, r.Role)
		if existing[ids[i]] && !r.Deleted {
			return fmt.Errorf("会话节点已被删除，请重新加载")
		}
		delete(existing, ids[i])
		if i == shared && i < len(old) && old[i] == ids[i] {
			shared++
		}
	}
	// A stale stream/title update must not erase another device's new
	// sibling. Legitimate deletion retains both rows as tombstones.
	if len(existing) > 0 {
		return fmt.Errorf("会话已更新，请重新加载后重试")
	}
	if shared < len(old) {
		if _, err = tx.Exec("DELETE FROM chat_messages WHERE session_key=? AND position>=?", key, shared); err != nil {
			return err
		}
	}
	stmt, err := tx.Prepare(`INSERT INTO chat_messages VALUES(?,?,?,?)
 ON CONFLICT(session_key,position) DO UPDATE SET payload=excluded.payload WHERE payload<>excluded.payload`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for i, msg := range messages {
		raw, err := a.transform(msg, false)
		if err != nil {
			return err
		}
		if _, err = stmt.Exec(ids[i], key, i, string(raw)); err != nil {
			return err
		}
	}
	return nil
}

// The V1 model history may be a suffix of the display transcript. Align
// backwards and stop on a mismatch rather than attach evidence to the wrong
// question. Cached content never participates in deterministic node IDs.
func preserveLegacyTurns(messages []map[string]any, state string) {
	if state == "" {
		return
	}
	var snapshot struct {
		Turns []json.RawMessage `json:"turns"`
	}
	if json.Unmarshal([]byte(state), &snapshot) != nil {
		return
	}
	for i, j := len(messages)-1, len(snapshot.Turns)-1; i > 0 && j >= 0; i, j = i-2, j-1 {
		q, a := messages[i-1], messages[i]
		if q["role"] != "user" || a["role"] != "assistant" || q["nodeId"] != a["nodeId"] {
			return
		}
		var turn struct {
			User struct {
				Role    string
				Content json.RawMessage
			}
			Assistant struct{ Role, Content string }
			Evidence  string
			Tools     []json.RawMessage `json:"tool_messages"`
		}
		raw := snapshot.Turns[j]
		if json.Unmarshal(raw, &turn) != nil || turn.User.Role != "user" || turn.Assistant.Role != "assistant" || turn.Assistant.Content != a["content"] {
			return
		}
		var question string
		if json.Unmarshal(turn.User.Content, &question) != nil {
			var parts []struct{ Type, Text string }
			if json.Unmarshal(turn.User.Content, &parts) != nil {
				return
			}
			for _, part := range parts {
				if part.Type == "text" {
					question += part.Text
				}
			}
		}
		text, ok := q["content"].(string)
		if !ok || text == "" || !strings.Contains(question, text) {
			return
		}
		if turn.Evidence != "" || len(turn.Tools) > 0 || question != text {
			a["legacyModelTurn"] = raw
		}
	}
}
