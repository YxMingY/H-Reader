package exchange

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"hreader/services/database"
)

var errTree = errors.New("会话树节点或父子关系无效")

type treeHeader struct {
	Version int    `json:"treeVersion"`
	Tip     string `json:"stateTip"`
}

type treeRow struct {
	ID      string `json:"nodeId"`
	Parent  string `json:"parentId"`
	Role    string `json:"role"`
	Kind    string `json:"kind"`
	Page    int    `json:"readingPage"`
	Quote   string `json:"quote"`
	Deleted bool   `json:"deleted"`
	Created string `json:"created_at"`
}

type turn struct {
	row          treeRow
	user, answer Message
}

type turns map[string]turn

func validNodeID(id string) bool {
	return id != "" && id != "$root" && len(id) <= 1024 && strings.TrimSpace(id) == id && !strings.ContainsRune(id, 0)
}

// Rows may arrive out of order. A parent must belong to this session, and
// each (node,role) has exactly one stable SQLite identity.
func parseTree(key string, h History) (turns, error) {
	if len(h.Rollbacks) != 0 || h.Anchor != "" {
		return nil, errTree
	}
	nodes := make(turns)
	for _, m := range h.Messages {
		var r treeRow
		if json.Unmarshal([]byte(m.Data), &r) != nil || !validNodeID(r.ID) || r.Page < 0 ||
			(r.Kind != "" && r.Kind != "inline") || (r.Role != "user" && r.Role != "assistant") ||
			m.ID != database.TreeMessageID(key, r.ID, r.Role) {
			return nil, errTree
		}
		n, exists := nodes[r.ID]
		if exists && (r.Parent != n.row.Parent || r.Deleted != n.row.Deleted) {
			return nil, errTree
		}
		if r.Role == "user" {
			if n.user.ID != "" {
				return nil, errTree
			}
			n.row, n.user = r, m
		} else {
			if n.answer.ID != "" {
				return nil, errTree
			}
			if !exists {
				n.row = r
			}
			n.answer = m
		}
		nodes[r.ID] = n
	}
	return nodes, nil
}

// Iterative parent-first traversal also rejects cycles and missing parents.
// Tie-breaking never depends on which peer initiated the round.
func (nodes turns) order() ([]string, error) {
	children := make(map[string][]string)
	for id, n := range nodes {
		children[n.row.Parent] = append(children[n.row.Parent], id)
	}
	for _, ids := range children {
		slices.SortFunc(ids, func(a, b string) int {
			if c := strings.Compare(nodes[b].row.Created, nodes[a].row.Created); c != 0 {
				return c
			}
			return strings.Compare(b, a)
		})
	}
	stack := children[""]
	order := make([]string, 0, len(nodes))
	for len(stack) > 0 {
		i := len(stack) - 1
		id := stack[i]
		stack = append(stack[:i], children[id]...)
		order = append(order, id)
	}
	if len(order) != len(nodes) {
		return nil, errTree
	}
	return order, nil
}

// ValidateTrees applies to both backup snapshots and network writes. A
// versionless history is legacy data, not an alternative encoding of a tree.
func ValidateTrees(s State) error {
	native := map[string]bool{}
	for key, h := range s.Chats {
		var header treeHeader
		data := s.Records[Key{"chat_sessions", key}].Data
		if json.Unmarshal([]byte(data), &header) != nil {
			return errTree
		}
		if header.Version == 0 {
			if header.Tip != "" {
				return errTree
			}
			if strings.HasPrefix(key, "chat:") {
				for _, m := range h.Messages {
					var row treeRow
					if json.Unmarshal([]byte(m.Data), &row) != nil || row.ID != "" || row.Parent != "" || row.Deleted {
						return errTree
					}
				}
			}
			continue
		}
		if header.Version != 1 || !strings.HasPrefix(key, "chat:") {
			return errTree
		}
		// Header and rows are serialized separately. Reject alternate
		// copies of the message list or cache embedded in the header.
		var fields map[string]json.RawMessage
		if json.Unmarshal([]byte(data), &fields) != nil || fields["messages"] != nil || fields["llm_state_json"] != nil {
			return errTree
		}
		native[key] = true
		nodes, err := parseTree(key, h)
		if err != nil {
			return err
		}
		if _, err = nodes.order(); err != nil {
			return err
		}
		if header.Tip != "" {
			if tip, ok := nodes[header.Tip]; !ok || tip.row.Deleted {
				return errTree
			}
		} else if h.State != "" {
			return errTree
		}
	}
	for fork, target := range s.Branches {
		if native[fork.Session] || native[target] {
			return errTree
		}
	}
	return nil
}

// A node is immutable. The only legal changes are completing a pending turn
// and retaining its rows as a tombstone. A stale peer cannot undo deletion.
func mergeRow(a, b Message, deleted bool) (Message, error) {
	if a.ID == "" {
		a = b
	}
	if b.ID == "" {
		b = a
	}
	if a.ID == "" {
		return Message{}, nil
	}
	if a.Data != b.Data {
		cleanA, err := rewrite(a.Data, "deleted", "")
		if err != nil {
			return Message{}, err
		}
		cleanB, err := rewrite(b.Data, "deleted", "")
		if err != nil {
			return Message{}, err
		}
		if cleanA != cleanB {
			// A V1 device may have trimmed its model history before migration.
			// Compare the immutable display rows, not optional legacy evidence.
			rowA, err := rewrite(cleanA, "legacyModelTurn", "")
			if err != nil {
				return Message{}, err
			}
			rowB, err := rewrite(cleanB, "legacyModelTurn", "")
			if err != nil || rowA != rowB {
				return Message{}, errors.New("同一会话节点的内容不一致")
			}
			if !deleted && (cleanA == rowA || cleanB == rowB) {
				if cleanA == rowA {
					return b, nil
				}
				return a, nil
			}
		}
	}
	if cmp := b.Version.CompareVersion(a.Version); cmp > 0 || cmp == 0 && b.Data > a.Data {
		a, b = b, a
	}
	if deleted {
		for _, m := range []Message{a, b} {
			var r treeRow
			if json.Unmarshal([]byte(m.Data), &r) == nil && r.Deleted {
				return m, nil
			}
		}
		// An in-flight answer completed after its user row was deleted.
		var obj map[string]json.RawMessage
		if json.Unmarshal([]byte(a.Data), &obj) != nil {
			return Message{}, errTree
		}
		obj["deleted"] = json.RawMessage("true")
		data, _ := json.Marshal(obj)
		a.Data = string(data)
		a.Version = database.Change{}
	}
	return a, nil
}

func (nodes turns) join(other turns) error {
	for id, b := range other {
		a, ok := nodes[id]
		if !ok {
			nodes[id] = b
			continue
		}
		if a.row.Parent != b.row.Parent {
			return errTree
		}
		deleted := a.row.Deleted || b.row.Deleted
		if a.user.ID == "" && b.user.ID != "" {
			a.row = b.row
		}
		a.row.Deleted = deleted
		var err error
		if a.user, err = mergeRow(a.user, b.user, a.row.Deleted); err != nil {
			return err
		}
		if a.answer, err = mergeRow(a.answer, b.answer, a.row.Deleted); err != nil {
			return err
		}
		nodes[id] = a
	}
	return nil
}

func (nodes turns) branches() int {
	seen := map[string]bool{}
	count := 0
	for _, v := range nodes {
		if v.row.Deleted {
			continue
		}
		if seen[v.row.Parent] {
			count++
		}
		seen[v.row.Parent] = true
	}
	return count
}

func (p *Plan) mergeTree(k Key, old, in Record, local, remote History) error {
	nodes, err := parseTree(k.ID, local)
	if err != nil {
		return err
	}
	incoming, err := parseTree(k.ID, remote)
	if err != nil {
		return err
	}
	// Header and model cache are an atomic pair. Never concatenate caches
	// or pick the state belonging to a different tip.
	r, state := old, local.State
	cachePath, additions := nodes, incoming
	if cmp := in.Version.CompareVersion(old.Version); cmp > 0 || cmp == 0 && (in.Data > old.Data || in.Data == old.Data && remote.State > state) {
		r, state = in, remote.State
		cachePath, additions = incoming, nodes
	}
	var header treeHeader
	if json.Unmarshal([]byte(r.Data), &header) != nil || header.Version != 1 {
		return errTree
	}
	before := nodes.branches()
	nodes = additions
	if err = nodes.join(cachePath); err != nil {
		return err
	}
	order, err := nodes.order()
	if err != nil {
		return err
	}
	p.Branches += max(0, nodes.branches()-before)

	h := History{State: state, Assets: slices.Concat(local.Assets, remote.Assets)}
	slices.Sort(h.Assets)
	h.Assets = slices.Compact(h.Assets)
	// A cache built after deletion already uses the projected path. Only
	// invalidate it when this merge changes that path, not on every sync.
	changed := map[string]bool{}
	count := 0
	for _, id := range order {
		start := len(h.Messages)
		n := nodes[id]
		prior := cachePath[id]
		changed[id] = changed[n.row.Parent] || prior.row.Deleted != n.row.Deleted ||
			prior.user.ID != n.user.ID || prior.answer.ID != n.answer.ID
		if n.user.ID != "" {
			h.Messages = append(h.Messages, n.user)
		}
		if n.answer.ID != "" {
			h.Messages = append(h.Messages, n.answer)
		}
		if !n.row.Deleted {
			count += len(h.Messages) - start
		}
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(r.Data), &fields) != nil {
		return errTree
	}
	if header.Tip == "" || changed[header.Tip] || nodes[header.Tip].row.Deleted || nodes[header.Tip].row.ID == "" {
		delete(fields, "stateTip")
		h.State = ""
	}
	if _, ok := fields["message_count"]; ok {
		fields["message_count"], _ = json.Marshal(count)
	}
	data, _ := json.Marshal(fields)
	if string(data) != r.Data {
		r.Data = string(data)
		p.Derived[k] = true
	}
	p.Result.Records[k], p.Result.Chats[k.ID] = r, h
	return nil
}
