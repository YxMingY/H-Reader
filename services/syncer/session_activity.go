package syncer

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"hreader/services/database"
	"hreader/services/exchange"
)

// Piggyback activity on the existing final version check. The version token
// itself is unchanged, and manual previews do not request activity.
type activityVersion struct {
	database.Version
	Answering []string `json:",omitempty"`
}

func answerDigests() []string {
	ids := database.AnsweringSessions()
	for i, id := range ids {
		ids[i] = digest([]byte(id))
	}
	return ids
}

func deferredSessions(a, b exchange.State, hashes []string) []string {
	if len(hashes) == 0 {
		return nil
	}
	active := map[string]bool{}
	for _, h := range hashes {
		active[h] = true
	}
	ids := map[string]bool{}
	for _, state := range []exchange.State{a, b} {
		for k := range state.Records {
			if k.Entity == "chat_sessions" && active[digest([]byte(k.ID))] {
				ids[k.ID] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(ids))
}

// Both peers apply the same exclusion to detached, validated states. Follow
// fork edges in both directions before filtering pins and inline note links.
func excludeSessions(a, b exchange.State, ids []string) (database.DeferredRecords, error) {
	sessions := map[string]bool{}
	edges := map[string][]string{}
	for _, state := range []exchange.State{a, b} {
		for fork, target := range state.Branches {
			edges[fork.Session] = append(edges[fork.Session], target)
			edges[target] = append(edges[target], fork.Session)
		}
	}
	queue := slices.Clone(ids)
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if sessions[id] {
			continue
		}
		k := exchange.Key{Entity: "chat_sessions", ID: id}
		_, left := a.Records[k]
		_, right := b.Records[k]
		if !left && !right {
			return nil, errInvalidConfirmation
		}
		sessions[id] = true
		queue = append(queue, edges[id]...)
	}
	deferred := database.DeferredRecords{"chat_sessions": sessions, "notes": {}, "annotations": {}}
	for _, state := range []exchange.State{a, b} {
		for k, r := range state.Records {
			if r.Data == "" || (k.Entity != "annotations" && k.Entity != "notes") {
				continue
			}
			var link struct {
				Session string `json:"sessionId"`
				Inline  string `json:"inlineConversationId"`
			}
			if json.Unmarshal([]byte(r.Data), &link) != nil {
				return nil, errInvalidWriteRecords
			}
			book, _, _ := strings.Cut(k.ID, ":")
			if (k.Entity == "annotations" && sessions["chat:"+book+":"+link.Session]) || (k.Entity == "notes" && sessions["inline:"+book+":"+link.Inline]) {
				deferred[k.Entity][k.ID] = true
			}
		}
	}
	for _, state := range []exchange.State{a, b} {
		maps.DeleteFunc(state.Records, func(k exchange.Key, _ exchange.Record) bool { return deferred[k.Entity][k.ID] })
		for id := range sessions {
			delete(state.Chats, id)
			delete(state.Ignored, id)
		}
		maps.DeleteFunc(state.Branches, func(f exchange.Fork, target string) bool { return sessions[f.Session] || sessions[target] })
	}
	return deferred, nil
}
