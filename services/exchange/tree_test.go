package exchange

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"hreader/services/database"
)

func treeMessage(id, parent, role string, extra string) Message {
	return Message{ID: database.TreeMessageID(chat, id, role), Data: fmt.Sprintf(`{"nodeId":%q,"parentId":%q,"role":%q%s}`, id, parent, role, extra)}
}

func treeSnapshot(tip string, ms int64, rows ...Message) State {
	s := NewState()
	h := History{Messages: rows}
	if tip != "" {
		h.State = fmt.Sprintf(`{"cache":%q}`, tip)
	}
	s.Chats[chat] = h
	put(s, Key{"chat_sessions", chat}, ms, fmt.Sprintf(`{"message_count":%d,"session_id":"s_1","stateTip":%q,"treeVersion":1}`, len(rows), tip))
	return s
}

func TestTreeUnionAndReplay(t *testing.T) {
	root := treeMessage("r", "", "user", "")
	answer := treeMessage("r", "", "assistant", "")
	left := treeMessage("l", "r", "user", `,"attachments":[{"hreader_asset":"x"}]`)
	right := treeMessage("s", "r", "user", `,"kind":"inline","quote":"word","readingPage":57`)
	reply := treeMessage("s", "r", "assistant", `,"modelTurn":{"hreader_asset":"y"}`)
	follow := treeMessage("t", "s", "user", "")
	a := treeSnapshot("l", 1, root, answer, left)
	b := treeSnapshot("t", 2, follow, answer, root, right, reply)
	for _, item := range []struct {
		s     State
		asset string
	}{{a, "x"}, {b, "y"}} {
		h := item.s.Chats[chat]
		h.Assets = []string{item.asset}
		item.s.Chats[chat] = h
		must(t, ValidateTrees(item.s))
	}
	pin := Key{"annotations", book + ":p"}
	put(b, pin, 3, `{"sessionId":"s_1","messageIndex":3}`)
	p := merge(t, a, b, Options{})
	reverse := merge(t, b, a, Options{})
	if !reflect.DeepEqual(p.Result, reverse.Result) || p.Branches != 1 || len(p.Result.Branches) != 0 || len(p.Result.Chats) != 1 {
		t.Fatal("not a deterministic single tree")
	}
	h := p.Result.Chats[chat]
	must(t, ValidateImages(h))
	if !slices.Equal(h.Messages, []Message{root, answer, left, right, reply, follow}) || h.State != b.Chats[chat].State || !slices.Equal(h.Assets, []string{"x", "y"}) {
		t.Fatal(h)
	}
	if !strings.Contains(p.Result.Records[pin].Data, `"nodeId":"s"`) {
		t.Fatal("pin did not follow node")
	}
	if got := p.Result.Records[Key{"chat_sessions", chat}].Data; !strings.Contains(got, `"message_count":6`) || !strings.Contains(got, `"stateTip":"t"`) {
		t.Fatal(got)
	}
	for _, stale := range []State{a, b, p.Result} {
		replay := merge(t, p.Result, stale, Options{})
		if !reflect.DeepEqual(replay.Result, p.Result) || len(replay.Updated)+len(replay.Added)+len(replay.Deleted) != 0 {
			t.Fatal("replay changed result", replay)
		}
	}
}

func TestTreeDeleteWinsOverStaleRowsButKeepsOfflineDescendant(t *testing.T) {
	a := treeSnapshot("", 1, treeMessage("p", "", "user", `,"deleted":true`), treeMessage("p", "", "assistant", `,"deleted":true`))
	b := treeSnapshot("c", 2, treeMessage("p", "", "user", ""), treeMessage("p", "", "assistant", ""), treeMessage("c", "p", "user", ""))
	pin := Key{"annotations", book + ":p"}
	put(b, pin, 5, `{"sessionId":"s_1","nodeId":"p","messageIndex":0}`)
	for _, p := range []Plan{merge(t, a, b, Options{}), merge(t, b, a, Options{})} {
		must(t, ValidateTrees(p.Result))
		h := p.Result.Chats[chat]
		if h.State != "" || strings.Contains(p.Result.Records[Key{"chat_sessions", chat}].Data, "stateTip") || !p.Result.Records[pin].deleted() {
			t.Fatal("stale state or pin")
		}
		if len(h.Messages) != 3 || !slices.Equal(h.Messages[:2], a.Chats[chat].Messages) || h.Messages[2] != b.Chats[chat].Messages[2] {
			t.Fatal("lost tombstone or surviving child")
		}
	}
}

func TestRebuiltCacheSurvivesStalePeer(t *testing.T) {
	a := treeSnapshot("c", 3, treeMessage("p", "", "user", `,"deleted":true`), treeMessage("c", "p", "user", ""))
	b := treeSnapshot("p", 2, treeMessage("p", "", "user", ""))
	for _, p := range []Plan{merge(t, a, b, Options{}), merge(t, b, a, Options{})} {
		if p.Result.Chats[chat].State != a.Chats[chat].State {
			t.Fatal("cache already based on projected path was discarded")
		}
	}
}

func TestInvalidTree(t *testing.T) {
	u := treeMessage("r", "", "user", "")
	for name, s := range map[string]State{
		"self":                 treeSnapshot("", 1, treeMessage("r", "r", "user", "")),
		"cycle":                treeSnapshot("", 1, treeMessage("r", "c", "user", ""), treeMessage("c", "r", "user", "")),
		"missing":              treeSnapshot("", 1, treeMessage("r", "missing", "user", "")),
		"duplicate":            treeSnapshot("", 1, u, u),
		"conflicting parent":   treeSnapshot("", 1, u, treeMessage("r", "other", "assistant", "")),
		"conflicting deletion": treeSnapshot("", 1, u, treeMessage("r", "", "assistant", `,"deleted":true`)),
		"invalid kind":         treeSnapshot("", 1, treeMessage("r", "", "user", `,"kind":"fork"`)),
		"invalid page":         treeSnapshot("", 1, treeMessage("r", "", "user", `,"readingPage":-1`)),
		"invalid tip":          treeSnapshot("unknown", 1, u),
		"reserved root":        treeSnapshot("", 1, treeMessage("$root", "", "user", "")),
		"wrong row ID":         treeSnapshot("", 1, Message{ID: "unrelated", Data: u.Data}),
	} {
		if ValidateTrees(s) == nil {
			t.Error(name)
		}
	}
	if _, err := Merge(treeSnapshot("", 1, u), treeSnapshot("", 2, treeMessage("r", "", "user", `,"content":"changed"`)), Options{}); err == nil {
		t.Fatal("accepted mutation")
	}
}

func TestMixedTreeUpgradeWithLegacyFork(t *testing.T) {
	legacy := NewState()
	root := Key{"chat_sessions", chat}
	child := Key{"chat_sessions", "chat:" + book + ":child"}
	put(legacy, root, 1, `{"session_id":"s_1"}`)
	put(legacy, child, 2, `{"session_id":"child"}`)
	common := Message{ID: "before", Data: `{"role":"user","content":"common"}`}
	legacy.Chats[chat] = History{Messages: []Message{common, {ID: "left", Data: `{"role":"user","content":"left"}`}}}
	legacy.Chats[child.ID] = History{Messages: []Message{common, {ID: "right", Data: `{"role":"user","content":"right"}`}}, Assets: []string{"attached"}}
	legacy.Branches[Fork{chat, "other"}] = child.ID
	pin := Key{"annotations", book + ":p"}
	put(legacy, pin, 3, `{"sessionId":"child","messageIndex":1}`)
	native := treeSnapshot("", 6)
	upgraded, err := database.UpgradeTree(chat, []byte(`{"messages":[`+common.Data+`]}`))
	must(t, err)
	var doc struct {
		Messages []json.RawMessage
		StateTip string
	}
	must(t, json.Unmarshal(upgraded, &doc))
	native.Chats[chat] = History{Messages: []Message{{ID: database.TreeMessageID(chat, doc.StateTip, "user"), Data: string(doc.Messages[0])}}}
	put(native, child, 7, "")
	for _, p := range []Plan{merge(t, legacy, native, Options{}), merge(t, native, legacy, Options{Backup: true})} {
		must(t, ValidateTrees(p.Result))
		h := p.Result.Chats[chat]
		if len(p.Result.Chats) != 1 || len(h.Messages) != 3 || len(p.Result.Branches) != 0 || len(h.Assets) != 1 {
			t.Fatal("legacy branches not consolidated", p.Result)
		}
		var x link
		must(t, json.Unmarshal([]byte(p.Result.Records[pin].Data), &x))
		if x.Session != "s_1" || !slices.ContainsFunc(h.Messages, func(m Message) bool {
			return m.ID == database.TreeMessageID(chat, x.Node, "user") && strings.Contains(m.Data, "right")
		}) {
			t.Fatal("legacy pin detached")
		}
	}
}

func TestLegacyEvidenceSurvivesAsymmetricHistoryRetention(t *testing.T) {
	trimmed := Message{ID: "a", Data: `{"content":"answer","nodeId":"a","role":"assistant"}`}
	full := Message{ID: "a", Data: `{"content":"answer","legacyModelTurn":{"evidence":"old source"},"nodeId":"a","role":"assistant"}`}
	for _, pair := range [][2]Message{{trimmed, full}, {full, trimmed}} {
		got, err := mergeRow(pair[0], pair[1], false)
		if err != nil || got.Data != full.Data {
			t.Fatal("lost evidence on replay", got, err)
		}
	}
	trimmed.Data = `{"content":"other","nodeId":"a","role":"assistant"}`
	if _, err := mergeRow(trimmed, full, false); err == nil {
		t.Fatal("accepted a different answer for one immutable node")
	}
}
