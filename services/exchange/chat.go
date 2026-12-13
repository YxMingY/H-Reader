package exchange

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"hreader/services/database"
)

func latest(v database.Change, h History) database.Change {
	for _, m := range h.Messages {
		if m.Version.CompareVersion(v) > 0 {
			v = m.Version
		}
	}
	for _, r := range h.Rollbacks {
		if r.Version.CompareVersion(v) > 0 {
			v = r.Version
		}
	}
	return v
}

func digest(messages []Message) string {
	sum := sha256.New()
	for _, m := range messages {
		fmt.Fprintln(sum, m.Data)
	}
	return fmt.Sprintf("%x", sum.Sum(nil))
}

// A cutoff applies to the history it replaced. A newly appended suffix
// after that tip wins if it is newer than the rollback.
func withdrawn(short, long History) bool {
	for _, r := range short.Rollbacks {
		if r.Cutoff != len(short.Messages) {
			continue
		}
		suffix := long.Messages[r.Cutoff:]
		if !slices.ContainsFunc(suffix, func(m Message) bool { return m.ID == r.Tip }) {
			continue
		}
		if r.Version.CompareVersion(latest(database.Change{}, History{Messages: suffix})) > 0 {
			return true
		}
	}
	return false
}

type route struct {
	cut    int
	target string
	next   *route
}

func sessionID(key string) string {
	_, rest, _ := strings.Cut(key, ":")
	_, id, _ := strings.Cut(rest, ":")
	return id
}

func common(a, b []Message) int {
	n := 0
	for n < len(a) && n < len(b) && a[n].Data == b[n].Data {
		n++
	}
	return n
}

// A peer may send our original history back under the branch ID it assigned.
// Match the persisted fork fingerprint before routing that copy to the original.
func mirrors(local, other State) map[string]string {
	out := map[string]string{}
	for fork, target := range other.Branches {
		if _, exists := local.Records[Key{"chat_sessions", target}]; exists {
			continue
		}
		original, ok := local.Chats[fork.Session]
		if !ok {
			continue
		}
		source, ok := other.Chats[fork.Session]
		if !ok {
			continue
		}
		n := common(original.Messages, source.Messages)
		if n < len(original.Messages) && digest(original.Messages[:n+1]) == fork.First {
			out[target] = fork.Session
		}
	}
	return out
}

func rewrite(data, field, value string) (string, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(data), &obj); err != nil || obj == nil {
		return "", fmt.Errorf("无效的 %s 记录", field)
	}
	if value == "" {
		delete(obj, field)
	} else {
		obj[field], _ = json.Marshal(value)
	}
	b, err := json.Marshal(obj)
	return string(b), err
}

// Fork copies need independent primary keys, even for the common prefix.
// Keep the original data for matching subsequent snapshots by content.
func forkCopy(target string, r Record, h History) (Record, History, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(r.Data), &fields); err != nil || fields == nil {
		return Record{}, History{}, fmt.Errorf("无效的 session_id 记录")
	}
	fields["session_id"], _ = json.Marshal(sessionID(target))
	if string(fields["agent_kind"]) == `"acp"` {
		// An imported fork cannot continue the external session of the original.
		delete(fields, "acp_session_id")
		fields["acp_restore_failed"] = json.RawMessage("true")
	}
	data, err := json.Marshal(fields)
	if err != nil {
		return Record{}, History{}, err
	}
	r.Data = string(data)
	r.Version.Record = target
	h.Messages = slices.Clone(h.Messages)
	remap := func(id string) string { return uuid.NewSHA1(uuid.NameSpaceURL, []byte(target+"\x00"+id)).String() }
	for i := range h.Messages {
		m := &h.Messages[i]
		m.ID = remap(m.ID)
		m.Version.Record = m.ID
	}
	h.Rollbacks = slices.Clone(h.Rollbacks)
	for i := range h.Rollbacks {
		rb := &h.Rollbacks[i]
		rb.Tip = remap(rb.Tip)
		rb.Version.Record = remap(rb.Version.Record)
	}
	return r, h, nil
}

func (p *Plan) chat(k Key, in Record, remote History) (route, error) {
	old, exists := p.Result.Records[k]
	local := p.Result.Chats[k.ID]
	take := func() {
		p.Result.Records[k] = in
		if in.deleted() {
			delete(p.Result.Chats, k.ID)
		} else {
			p.Result.Chats[k.ID] = remote
		}
	}
	if !exists || old.deleted() || in.deleted() {
		if !exists || latest(in.Version, remote).CompareVersion(latest(old.Version, local)) > 0 {
			take()
		}
		return route{}, nil
	}
	a, b := local.Messages, remote.Messages
	// Independent legacy migrations can assign different IDs to identical JSON.
	n := common(a, b)
	// Preserve stable IDs for the prefix when two legacy copies assigned
	// different IDs. The suffix and AI state travel together.
	if n > 0 && (n == len(a) || n == len(b)) {
		remote.Messages = slices.Clone(b)
		copy(remote.Messages[:n], a[:n])
	}
	switch {
	case n == len(a) && n == len(b):
		if in.Version.CompareVersion(old.Version) > 0 {
			take()
		}
	case n == len(a):
		if !withdrawn(local, remote) {
			take()
		}
	case n == len(b):
		if withdrawn(remote, local) {
			take()
		}
	case strings.HasPrefix(k.ID, "inline:"):
		p.Result.Ignored[k.ID] = [2]string{digest(a), digest(b)}
	default:
		fork := Fork{k.ID, digest(b[:n+1])}
		target := p.Result.Branches[fork]
		if target == "" {
			prefix := strings.SplitN(k.ID, ":", 3)
			if len(prefix) != 3 {
				return route{}, fmt.Errorf("会话标识无效")
			}
			target = fmt.Sprintf("chat:%s:s_%x", prefix[1], sha256.Sum256([]byte(k.ID+fork.First)))
			p.Result.Branches[fork] = target
		}
		dest := Key{"chat_sessions", target}
		if target == k.ID || sessionID(target) == "" || !strings.HasPrefix(target, strings.TrimSuffix(k.ID, sessionID(k.ID))) {
			return route{}, fmt.Errorf("会话分支映射无效")
		}
		copyRecord, copyHistory, err := forkCopy(target, in, remote)
		if err != nil {
			return route{}, err
		}

		if _, ok := p.Result.Records[dest]; !ok {
			p.Result.Records[dest] = copyRecord
			p.Result.Chats[target] = copyHistory
			p.Branches++
			p.Derived[dest] = true
		} else {
			// Follow existing mappings on later appends without copying the fork again.
			if p.visiting[target] {
				return route{}, fmt.Errorf("会话分支存在循环")
			}
			p.visiting[k.ID] = true
			next, err := p.chat(dest, copyRecord, copyHistory)
			delete(p.visiting, k.ID)
			if err != nil {
				return route{}, err
			}
			if next.target != "" {
				return route{n, target, &next}, nil
			}
			p.Derived[dest] = true
		}
		return route{cut: n, target: target}, nil
	}
	return route{}, nil
}
