package database

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestLegacyTreeFamilyMigration(t *testing.T) {
	s := openTest(t, t.TempDir(), true)
	hash := strings.Repeat("a", 40)
	session := func(id string) Session { return Session{Book: hash, ID: id} }
	save := func(id string, answers ...string) {
		messages := []any{}
		for _, a := range answers {
			messages = append(messages, map[string]string{"role": "user", "content": "Q"}, map[string]string{"role": "assistant", "content": a})
		}
		if err := session(id).Save(map[string]any{"session_id": id, "messages": messages, "llm_state_json": "{}"}); err != nil {
			t.Fatal(err)
		}
	}
	save("main", "A", "B", "old")
	save("main", "A", "B")
	save("fork", "A", "C")
	save("nested", "A", "C", "D")
	if _, err := s.db.Exec("INSERT INTO chat_branches VALUES(?,?,?),(?,?,?)", session("main").key(), "1", session("fork").key(), session("fork").key(), "2", session("nested").key()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO annotations VALUES(?, 'p', '{"sessionId":"fork","messageIndex":3}')`, hash); err != nil {
		t.Fatal(err)
	}
	if err := MigrateConversationTrees(hash); err != nil {
		t.Fatal(err)
	}
	var result struct {
		Messages    []treeRow
		StateTip    string
		TreeVersion int
	}
	if err := session("main").Load(&result); err != nil {
		t.Fatal(err)
	}
	m := result.Messages
	if result.TreeVersion != 1 || len(m) != 8 || m[2].ParentID != m[0].NodeID || m[4].ParentID != m[0].NodeID || m[6].ParentID != m[4].NodeID || result.StateTip != m[2].NodeID {
		t.Fatal(result)
	}
	var pin, owner string
	if err := s.db.QueryRow("SELECT json_extract(payload,'$.nodeId'),json_extract(payload,'$.sessionId') FROM annotations").Scan(&pin, &owner); err != nil || pin != m[4].NodeID || owner != "main" {
		t.Fatal(err, pin, owner)
	}
	for table, n := range map[string]int{"chat_sessions": 1, "chat_branches": 0, "chat_rollbacks": 0, "legacy_chat_archive": 3, "chat_messages": 8} {
		if scalar(t, s, "SELECT count(*) FROM "+table) != n {
			t.Fatal(table)
		}
	}
	n := scalar(t, s, "SELECT count(*) FROM change_log")
	if err := MigrateConversationTrees(hash); err != nil || scalar(t, s, "SELECT count(*) FROM change_log") != n {
		t.Fatal("non-idempotent", err)
	}
}

func TestLegacyTreeStableAcrossSerialization(t *testing.T) {
	id := func(v string) string {
		raw, err := UpgradeTree("chat::s", []byte(v))
		if err != nil {
			t.Fatal(err)
		}
		var d struct{ StateTip string }
		if err = json.Unmarshal(raw, &d); err != nil {
			t.Fatal(err)
		}
		return d.StateTip
	}
	a := id(`{"messages":[{"role":"user","content":"hello","nested":{"b":1,"a":2}}]}`)
	b := id(`{"messages":[{"nested":{"a":2,"b":1},"content":"hello","role":"user"}]}`)
	if a == "" || a != b {
		t.Fatal(a, b)
	}
}

func TestTreeStaleSaveCannotDropOrReviveNodes(t *testing.T) {
	s := openTest(t, t.TempDir(), true)
	session := Session{ID: "concurrent"}
	row := map[string]any{"nodeId": "root", "role": "user", "content": "A"}
	save := func(rows ...any) error {
		return session.Save(map[string]any{"session_id": session.ID, "treeVersion": 1, "messages": rows})
	}
	if err := save(row); err != nil {
		t.Fatal(err)
	}
	if err := save(); err == nil {
		t.Fatal("accepted stale history")
	}
	row["deleted"] = true
	if err := save(row); err != nil {
		t.Fatal(err)
	}
	delete(row, "deleted")
	if err := save(row); err == nil {
		t.Fatal("revived a deleted node")
	}
	if scalar(t, s, "SELECT count(*) FROM chat_messages WHERE json_extract(payload,'$.deleted')=1") != 1 {
		t.Fatal("lost deletion record")
	}
}

func TestTreeMigrationRollsBackWholeFamily(t *testing.T) {
	s := openTest(t, t.TempDir(), true)
	for _, id := range []string{"a", "b"} {
		err := (Session{ID: id}).Save(map[string]any{"session_id": id, "messages": []any{map[string]any{"content": id, "role": "user"}}})
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec(`INSERT INTO chat_branches VALUES('chat::a','old','chat::b');
 CREATE TRIGGER migration_fault BEFORE DELETE ON chat_sessions BEGIN SELECT RAISE(ABORT,'simulated write fault'); END;`); err != nil {
		t.Fatal(err)
	}
	before := scalar(t, s, "SELECT count(*) FROM change_log")
	if err := MigrateConversationTrees(""); err == nil {
		t.Fatal("write fault ignored")
	}
	if scalar(t, s, "SELECT count(*) FROM chat_sessions") != 2 ||
		scalar(t, s, "SELECT count(*) FROM chat_messages WHERE json_extract(payload,'$.nodeId') IS NULL") != 2 ||
		scalar(t, s, "SELECT count(*) FROM chat_branches") != 1 ||
		scalar(t, s, "SELECT count(*) FROM change_log") != before ||
		scalar(t, s, "SELECT count(*) FROM legacy_chat_archive") != 0 {
		t.Fatal("partial tree migration persisted")
	}
	if _, err := s.db.Exec("DROP TRIGGER migration_fault"); err != nil {
		t.Fatal(err)
	}
	if err := MigrateConversationTrees(""); err != nil {
		t.Fatal(err)
	}
	if scalar(t, s, "SELECT count(*) FROM chat_sessions") != 1 || scalar(t, s, "SELECT count(*) FROM legacy_chat_archive") != 2 {
		t.Fatal("migration retry failed")
	}
}
