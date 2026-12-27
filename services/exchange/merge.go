package exchange

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"hreader/services/config"
)

type Choice string

const (
	Local Choice = "local"
	Other Choice = "other"
)

type Options struct {
	Backup, RestorePrompts bool
	DeferProgress          string
	Baseline               *State
	LocalSettings          map[string]bool
	OtherSettings          map[string]bool
	Choices                map[string]Choice
	OnlyNew                bool
	DeferKeyConflicts      bool
}
type Conflict struct{ ProfileID, LocalHint, OtherHint string }
type Plan struct {
	Result State `json:"-"`
	// Derived records need new local versions at commit, never a reused origin ID.
	Derived                 map[Key]bool `json:"-"`
	Added, Updated, Deleted []Key
	Conflicts               []Conflict
	DeferredConfig          map[string][]string `json:"-"`
	Branches, Skipped       int
	visiting                map[string]bool
}

func sorted(records map[Key]Record) []Key {
	return slices.SortedFunc(maps.Keys(records), func(a, b Key) int {
		if n := strings.Compare(a.Entity, b.Entity); n != 0 {
			return n
		}
		return strings.Compare(a.ID, b.ID)
	})
}

// Merge produces a detached logical result. No writes, clock reads or new
// source sequence numbers occur during preview. Re-run with Choices to resolve.
func Merge(local, other State, opt Options) (Plan, error) {
	original := local
	var err error
	if !opt.OnlyNew {
		if local, err = upgradeMixed(local, other); err != nil {
			return Plan{}, err
		}
	}
	if other, err = upgradeMixed(other, local); err != nil {
		return Plan{}, err
	}
	result := NewState()
	maps.Copy(result.Records, local.Records)
	maps.Copy(result.Chats, local.Chats)
	maps.Copy(result.Branches, local.Branches)
	maps.Copy(result.Ignored, local.Ignored)
	p := Plan{Result: result, Derived: map[Key]bool{}, visiting: map[string]bool{}}
	routes := map[string]route{}
	mirrored := mirrors(local, other)
	keys := sorted(other.Records)
	for _, k := range keys {
		r := other.Records[k]
		old, exists := local.Records[k]
		if k.Entity == "reading_progress" && k.ID == opt.DeferProgress {
			continue
		}
		if opt.OnlyNew && (exists || r.deleted()) {
			continue
		}
		switch k.Entity {
		case "chat_sessions":
			if target, ok := mirrored[k.ID]; ok {
				routes[k.ID] = route{target: target}
				p.Skipped++
				continue
			}
			rt, err := p.chat(k, r, other.Chats[k.ID])
			if err != nil {
				return Plan{}, err
			}
			routes[k.ID] = rt
		case "settings":
			if strings.HasPrefix(k.ID, "api:") {
				continue
			}
			// Legacy overrides have no edit timestamps. Preserve both until a user
			// selects one. The shared choice receives a new version on both devices.
			if !opt.Backup && config.IsPromptID(k.ID) && exists && !old.deleted() && !r.deleted() && old.Data != r.Data && old.Version.ChangedMS == 0 && r.Version.ChangedMS == 0 {
				switch opt.Choices[k.ID] {
				case Local, Other:
					if opt.Choices[k.ID] == Other {
						result.Records[k] = r
					}
					p.Derived[k] = true
				default:
					p.Conflicts = append(p.Conflicts, Conflict{ProfileID: k.ID})
				}
				continue
			}
			if !exists || r.Version.CompareVersion(old.Version) > 0 {
				result.Records[k] = r
			}
		case "annotations":
			continue
		default:
			if !exists || r.Version.CompareVersion(old.Version) > 0 {
				result.Records[k] = r
			}
		}
	}
	// Apply any subsequent append on a returned copy after the peer's main history.
	for _, k := range keys {
		target, ok := mirrored[k.ID]
		if !ok || k.Entity != "chat_sessions" || opt.OnlyNew {
			continue
		}
		remote := other.Chats[k.ID]
		current := p.Result.Chats[target]
		if common(current.Messages, remote.Messages) == len(remote.Messages) {
			continue
		}
		dest := Key{"chat_sessions", target}
		r, h, err := forkCopy(target, other.Records[k], remote)
		if err != nil {
			return Plan{}, err
		}
		next, err := p.chat(dest, r, h)
		if err != nil {
			return Plan{}, err
		}
		routes[k.ID] = route{target: target, next: &next}
		p.Derived[dest] = true
	}
	for f, target := range other.Branches {
		if _, ok := result.Branches[f]; !ok {
			if _, ok := result.Chats[target]; ok && mirrored[target] == "" {
				result.Branches[f] = target
			}
		}
	}
	if err := p.settings(local, other, opt); err != nil {
		return Plan{}, err
	}
	if opt.DeferKeyConflicts {
		for _, conflict := range p.Conflicts {
			if config.IsPromptID(conflict.ProfileID) {
				p.DeferredConfig[conflict.ProfileID] = []string{conflict.ProfileID}
			}
		}
	}
	if err := p.links(local, other, routes, opt.OnlyNew); err != nil {
		return Plan{}, err
	}
	p.diff(original, other)
	return p, nil
}

func (p *Plan) diff(local, other State) {
	result := p.Result
	for _, k := range sorted(result.Records) {
		r := result.Records[k]
		old, exists := local.Records[k]
		unchanged := exists && old == r
		if unchanged && k.Entity == "chat_sessions" {
			unchanged = reflect.DeepEqual(local.Chats[k.ID], result.Chats[k.ID])
		}
		// Selecting the local key is itself an operation to propagate.
		if p.Derived[k] && (strings.HasPrefix(k.ID, "api:key:") || config.IsPromptID(k.ID)) {
			unchanged = false
		}
		if unchanged {
			if _, ok := other.Records[k]; ok {
				p.Skipped++
			}
			delete(p.Derived, k)
			continue
		}
		// Legacy-to-tree projection clears the operation ID: the old
		// change must never be reused for rewritten headers or pins.
		if r.Version.ID == "" && r.Version.Device != "" && (k.Entity == "chat_sessions" || k.Entity == "annotations") {
			p.Derived[k] = true
		}
		switch {
		case r.deleted():
			p.Deleted = append(p.Deleted, k)
		case !exists || old.deleted():
			p.Added = append(p.Added, k)
		default:
			p.Updated = append(p.Updated, k)
		}
	}
}

type link struct {
	Session string `json:"sessionId"`
	Node    string `json:"nodeId"`
	Index   int    `json:"messageIndex"`
	Inline  string `json:"inlineConversationId"`
}

func (p *Plan) links(local, other State, routes map[string]route, onlyNew bool) error {
	fromPeer := map[Key]bool{}
	for k, r := range other.Records {
		if k.Entity != "annotations" {
			continue
		}
		old, ok := local.Records[k]
		if onlyNew && (ok || r.deleted()) || ok && old.Version.CompareVersion(r.Version) >= 0 {
			continue
		}
		if !r.deleted() {
			var pin link
			if err := json.Unmarshal([]byte(r.Data), &pin); err != nil {
				return err
			}
			book, _, _ := strings.Cut(k.ID, ":")
			key := "chat:" + book + ":" + pin.Session
			if onlyNew && !isTree(local.Records[Key{"chat_sessions", key}]) {
				if current, exists := local.Chats[key]; exists && pin.Index >= common(current.Messages, other.Chats[key].Messages) {
					continue
				}
			}
			target := key
			first := routes[key]
			for rt := &first; rt != nil && rt.target != "" && pin.Index >= rt.cut; rt = rt.next {
				target = rt.target
			}
			if target != key {
				if ok && !old.deleted() {
					var existing link
					if err := json.Unmarshal([]byte(old.Data), &existing); err != nil {
						return err
					}
					if existing.Session != sessionID(target) {
						continue
					}
				}
				var err error
				r.Data, err = rewrite(r.Data, "sessionId", sessionID(target))
				if err != nil {
					return err
				}
				// Both peers keep their own IDs for mirrored branches. Once
				// remapped, an identical pin already has the right local owner.
				if ok && same(old, r) {
					continue
				}
				p.Derived[k] = true
			}
		}
		p.Result.Records[k] = r
		fromPeer[k] = true
	}
	liveNodes := map[string]map[string]bool{}
	for k, r := range p.Result.Records {
		if r.deleted() || (k.Entity != "notes" && k.Entity != "annotations") {
			continue
		}
		if _, exists := local.Records[k]; onlyNew && exists {
			continue
		}
		var x link
		if err := json.Unmarshal([]byte(r.Data), &x); err != nil {
			return err
		}
		book, _, _ := strings.Cut(k.ID, ":")
		if k.Entity == "notes" {
			if x.Inline == "" {
				continue
			}
			session := p.Result.Records[Key{"chat_sessions", "inline:" + book + ":" + x.Inline}]
			if !session.deleted() {
				continue
			}
			data, err := rewrite(r.Data, "inlineConversationId", "")
			if err != nil {
				return err
			}
			r.Data = data
		} else {
			if x.Session == "" {
				continue
			}
			id := "chat:" + book + ":" + x.Session
			session, known := p.Result.Records[Key{"chat_sessions", id}]
			if !known {
				continue
			}
			if x.Index < 0 {
				return fmt.Errorf("无效的消息位置")
			}
			if isTree(session) {
				if liveNodes[id] == nil {
					liveNodes[id] = map[string]bool{}
					for _, m := range p.Result.Chats[id].Messages {
						var row treeRow
						if json.Unmarshal([]byte(m.Data), &row) != nil {
							return errTree
						}
						liveNodes[id][row.ID] = !row.Deleted
					}
				}
				// Resolve positional pins in their original history, never in the
				// re-ordered union. Keep the path-relative index for same-turn roles.
				if x.Node == "" {
					source := local
					if fromPeer[k] {
						source = other
					}
					var row treeRow
					messages := source.Chats[id].Messages
					if x.Index < len(messages) && json.Unmarshal([]byte(messages[x.Index].Data), &row) == nil && row.ID != "" {
						x.Node = row.ID
						data, err := rewrite(r.Data, "nodeId", x.Node)
						if err != nil {
							return err
						}
						r.Data = data
						p.Result.Records[k] = r
						p.Derived[k] = true
					}
				}
				if liveNodes[id][x.Node] {
					continue
				}
			} else if !session.deleted() && x.Index < len(p.Result.Chats[id].Messages) {
				continue
			}
			if onlyNew {
				delete(p.Result.Records, k)
				continue
			}
			r.Data = ""
			r.Version.Operation = "delete"
		}
		p.Result.Records[k] = r
		p.Derived[k] = true
	}
	return nil
}
