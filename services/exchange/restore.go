package exchange

import (
	"maps"
	"strings"

	"hreader/services/config"
)

// Restore covers all reading data for full backups, or just the listed
// books. Absent configuration categories must survive either kind of restore.
func Restore(local, other State, full, providers, mode bool, opt Options) (Plan, error) {
	books := map[string]bool{}
	for k := range other.Records {
		if k.Entity == "books" {
			books[k.ID] = true
		}
	}
	scoped := func(k Key) bool {
		if k.Entity == "settings" {
			return full && ((opt.RestorePrompts && config.IsPromptID(k.ID)) || (providers && strings.HasPrefix(k.ID, "api:")) || (mode && k.ID == "preferences:pdfReadingMode"))
		}
		if full {
			return true
		}
		id := k.ID
		if k.Entity == "chat_sessions" {
			_, id, _ = strings.Cut(id, ":")
		}
		hash, _, _ := strings.Cut(id, ":")
		return books[hash]
	}
	result := NewState()
	maps.Copy(result.Records, local.Records)
	maps.Copy(result.Chats, local.Chats)
	maps.Copy(result.Branches, local.Branches)
	maps.Copy(result.Ignored, local.Ignored)
	p := Plan{Result: result, Derived: map[Key]bool{}}
	for k, r := range local.Records {
		if !scoped(k) || r.deleted() {
			continue
		}
		if k.Entity == "chat_sessions" {
			delete(result.Chats, k.ID)
			delete(result.Ignored, k.ID)
		}
		r.Data = ""
		r.Version.Operation = "delete"
		result.Records[k] = r
	}
	for f := range result.Branches {
		if scoped(Key{"chat_sessions", f.Session}) {
			delete(result.Branches, f)
		}
	}
	maps.Copy(result.Branches, other.Branches)
	maps.Copy(result.Chats, other.Chats)
	for k, r := range other.Records {
		if scoped(k) {
			result.Records[k] = r
		}
	}
	if providers && full {
		// Keep the backup's IDs and model selections. An explicit local choice
		// retains the local endpoint and credential together.
		check := Plan{Result: NewState(), Derived: map[Key]bool{}}
		if err := check.settings(local, other, opt); err != nil {
			return Plan{}, err
		}
		p.Conflicts = check.Conflicts
		for id, choice := range opt.Choices {
			if choice != Local {
				continue
			}
			pk := Key{"settings", "api:profile:" + id}
			old, ok := local.Records[pk]
			if !ok {
				continue
			}
			ep, _ := endpoint(old)
			for k, r := range other.Records {
				if k.Entity != "settings" || !strings.HasPrefix(k.ID, "api:profile:") {
					continue
				}
				dest := strings.TrimPrefix(k.ID, "api:profile:")
				otherEP, _ := endpoint(r)
				if dest != id && ep != otherEP {
					continue
				}
				key := Key{"settings", "api:key:" + dest}
				value := local.Records[Key{"settings", "api:key:" + id}]
				value.Version.Record = key.ID
				result.Records[key] = value
				if dest == id && ep != otherEP {
					result.Records[k] = old
				}
			}
		}
	}
	p.diff(local, other)
	for _, list := range [][]Key{p.Added, p.Updated, p.Deleted} {
		for _, k := range list {
			p.Derived[k] = true
		}
	}
	return p, nil
}
