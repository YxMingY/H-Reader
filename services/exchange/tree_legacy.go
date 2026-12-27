package exchange

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"hreader/services/database"
)

func isTree(r Record) bool {
	var header treeHeader
	return r.Data != "" && json.Unmarshal([]byte(r.Data), &header) == nil && header.Version == 1
}

// A peer can migrate a book while the other still has a linear transcript
// (or the other side can be an old archive). Project the entire fork family
// before comparing session tombstones, otherwise the migrated peer's branch
// deletions can swallow offline additions on a legacy branch.
func upgradeMixed(s, peer State) (State, error) {
	parents := map[string]string{}
	for f, child := range s.Branches {
		parents[child] = f.Session
	}
	roots := map[string]string{}
	resolved := map[string]string{}
	for key := range s.Chats {
		if !strings.HasPrefix(key, "chat:") {
			continue
		}
		root := key
		var path []string
		for parents[root] != "" {
			if known := resolved[root]; known != "" {
				root = known
				break
			}
			if len(path) >= len(parents) {
				return State{}, errTree
			}
			path = append(path, root)
			root = parents[root]
		}
		for _, child := range path {
			resolved[child] = root
		}
		k := Key{"chat_sessions", root}
		if !isTree(s.Records[k]) && isTree(peer.Records[k]) {
			roots[key] = root
		}
	}
	if len(roots) == 0 {
		return s, nil
	}
	out := State{Records: maps.Clone(s.Records), Chats: maps.Clone(s.Chats), Branches: maps.Clone(s.Branches), Ignored: s.Ignored}
	paths := map[string][]string{}
	seen := map[string]bool{}
	for key, root := range roots {
		if roots[root] == "" {
			return State{}, errTree
		}
		if key == root {
			h := s.Chats[root]
			out.Chats[root] = History{State: h.State, Assets: slices.Clone(h.Assets)}
		}
	}
	for _, key := range slices.Sorted(maps.Keys(roots)) {
		root := roots[key]
		k := Key{"chat_sessions", key}
		r, h := s.Records[k], s.Chats[key]
		var doc map[string]json.RawMessage
		if json.Unmarshal([]byte(r.Data), &doc) != nil || doc == nil {
			return State{}, errTree
		}
		raw := make([]json.RawMessage, len(h.Messages))
		for i, m := range h.Messages {
			raw[i] = json.RawMessage(m.Data)
		}
		var err error
		if doc["messages"], err = json.Marshal(raw); err != nil {
			return State{}, err
		}
		encoded, err := json.Marshal(doc)
		if err != nil {
			return State{}, err
		}
		upgraded, err := database.UpgradeTreeWithState(root, encoded, h.State)
		if err != nil {
			return State{}, err
		}
		if json.Unmarshal(upgraded, &doc) != nil || json.Unmarshal(doc["messages"], &raw) != nil {
			return State{}, errTree
		}
		combined := out.Chats[root]
		paths[key] = make([]string, len(raw))
		for i, data := range raw {
			var row treeRow
			if json.Unmarshal(data, &row) != nil {
				return State{}, errTree
			}
			paths[key][i] = row.ID
			id := database.TreeMessageID(root, row.ID, row.Role)
			if !seen[id] {
				seen[id] = true
				combined.Messages = append(combined.Messages, Message{ID: id, Data: string(data)})
			}
		}
		if key == root {
			delete(doc, "messages")
			data, _ := json.Marshal(doc)
			r.Data = string(data)
			if len(raw) == 0 {
				combined.State = ""
			}
		} else {
			combined.Assets = append(combined.Assets, h.Assets...)
			delete(out.Chats, key)
			r.Data = ""
			r.Version.Operation = "delete"
		}
		r.Version.ID = ""
		out.Records[k] = r
		out.Chats[root] = combined
	}
	for f, target := range out.Branches {
		if roots[target] != "" {
			delete(out.Branches, f)
		}
	}
	for k, r := range s.Records {
		if k.Entity != "annotations" || r.deleted() {
			continue
		}
		var pin link
		if json.Unmarshal([]byte(r.Data), &pin) != nil {
			return State{}, errTree
		}
		book, _, _ := strings.Cut(k.ID, ":")
		key := "chat:" + book + ":" + pin.Session
		if root := roots[key]; root != "" {
			var err error
			if r.Data, err = rewrite(r.Data, "sessionId", sessionID(root)); err != nil {
				return State{}, err
			}
			if pin.Index >= 0 && pin.Index < len(paths[key]) {
				if r.Data, err = rewrite(r.Data, "nodeId", paths[key][pin.Index]); err != nil {
					return State{}, err
				}
			}
			r.Version.ID = ""
			out.Records[k] = r
		}
	}
	return out, nil
}
