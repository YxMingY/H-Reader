package syncer

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"testing"

	"hreader/services/database"
	"hreader/services/exchange"
)

func TestFullAndIncrementalProduceEquivalentBusinessPlans(t *testing.T) {
	book, shared := strings.Repeat("a", 40), strings.Repeat("b", 40)
	mainChat := "chat:" + book + ":main"
	rollbackChat := "chat:" + book + ":rollback"
	inlineChat := "inline:" + book + ":fork"
	deletedInline := "inline:" + book + ":deleted"
	secret := []byte("synthetic round credential mask")
	a, b := exchange.NewState(), exchange.NewState()
	put := func(s exchange.State, entity, id string, n int64, data string) {
		op := "update"
		if data == "" {
			op = "delete"
		}
		s.Records[exchange.Key{Entity: entity, ID: id}] = exchange.Record{
			Version: database.Change{Entity: entity, Record: id, ID: fmt.Sprintf("qa-%d", n), Device: "synthetic", ChangedMS: n, Operation: op},
			Data:    data,
		}
	}
	for _, s := range []exchange.State{a, b} {
		put(s, "books", shared, 1, `{"filename":"Unchanged.pdf"}`)
		put(s, "books", book, 1, `{"filename":"Compare.pdf"}`)
		put(s, "settings", "api:profile:test", 1, `{"id":"test","provider":"custom","base_url":"https://example.invalid","models":["qa","qa2"]}`)
		put(s, "settings", "api:inline", 1, `{"profileId":"test","model":"qa"}`)
	}
	put(a, "reading_progress", book, 2, `{"page":17}`)
	put(b, "reading_progress", book, 3, `{"page":2}`)
	put(a, "notes", book+":edit-v-delete", 4, `{"text":"outdated"}`)
	put(b, "notes", book+":edit-v-delete", 7, "")
	put(a, "notes", book+":kept-note", 4, `{"text":"keep me","inlineConversationId":"deleted"}`)
	put(a, "chat_sessions", deletedInline, 3, `{"id":"deleted"}`)
	put(b, "chat_sessions", deletedInline, 10, "")
	a.Chats[deletedInline] = exchange.History{Messages: []exchange.Message{{ID: "older", Data: `{"content":"expired"}`}}}
	put(a, "settings", "api:key:test", 4, `"synthetic-key-a"`)
	put(b, "settings", "api:key:test", 8, `"synthetic-key-b"`)
	put(a, "settings", "api:sidebar", 3, `{"profileId":"test","model":"qa"}`)
	put(b, "settings", "api:sidebar", 7, `{"profileId":"test","model":"qa2"}`)
	for _, item := range []struct {
		st   exchange.State
		side string
		when int64
	}{{a, "a", 5}, {b, "b", 6}} {
		put(item.st, "chat_sessions", mainChat, item.when, `{"session_id":"main"}`)
		put(item.st, "chat_sessions", inlineChat, item.when, `{"id":"fork"}`)
		h := exchange.History{
			Messages: []exchange.Message{
				{ID: "shared", Data: `{"content":"common"}`},
				{ID: item.side, Data: fmt.Sprintf(`{"content":"synthetic turn %s"}`, item.side), Version: database.Change{ChangedMS: item.when}},
			},
			State: fmt.Sprintf(`{"side":"%s"}`, item.side),
		}
		item.st.Chats[mainChat] = h
		item.st.Chats[inlineChat] = h
		put(item.st, "annotations", book+":"+item.side+"-common-pin", item.when, `{"sessionId":"main","messageIndex":0}`)
		put(item.st, "annotations", book+":"+item.side+"-suffix-pin", item.when, `{"sessionId":"main","messageIndex":1}`)
	}
	put(a, "chat_sessions", rollbackChat, 9, `{"session_id":"rollback"}`)
	put(b, "chat_sessions", rollbackChat, 3, `{"session_id":"rollback"}`)
	common := exchange.Message{ID: "rollback-base", Data: `{"content":"base"}`}
	a.Chats[rollbackChat] = exchange.History{
		Messages:  []exchange.Message{common},
		Rollbacks: []exchange.Rollback{{Cutoff: 1, Tip: "removed", Version: database.Change{ID: "undo", ChangedMS: 9}}},
	}
	b.Chats[rollbackChat] = exchange.History{
		Messages: []exchange.Message{common, {ID: "removed", Data: `{"content":"withdrawn suffix"}`, Version: database.Change{ChangedMS: 4}}},
	}
	for _, direction := range [][2]exchange.State{{a, b}, {b, a}} {
		loc, err := pack(direction[0], nil, secret)
		if err != nil {
			t.Fatal(err)
		}
		peer, err := pack(direction[1], nil, secret)
		if err != nil {
			t.Fatal(err)
		}
		before, _, err := loc.unpack()
		if err != nil {
			t.Fatal(err)
		}
		other, _, err := peer.unpack()
		if err != nil {
			t.Fatal(err)
		}
		names := []string{"book:" + book, "settings"}
		localDelta, _, err := filterGroups(loc, names).unpack()
		if err != nil {
			t.Fatal(err)
		}
		remoteDelta, _, err := filterGroups(peer, names).unpack()
		if err != nil {
			t.Fatal(err)
		}
		for _, choice := range []exchange.Choice{"", exchange.Local, exchange.Other} {
			opt := exchange.Options{
				Choices:       map[string]exchange.Choice{"test": choice},
				LocalSettings: map[string]bool{"api:key:test": false, "api:sidebar": false},
				OtherSettings: map[string]bool{"api:key:test": false, "api:sidebar": false},
			}
			full, err := exchange.Merge(before, other, opt)
			if err != nil {
				t.Fatal(err)
			}
			delta, err := exchange.Merge(localDelta, remoteDelta, opt)
			if err != nil {
				t.Fatal(err)
			}
			commonKey := exchange.Key{Entity: "books", ID: shared}
			delta.Result.Records[commonKey] = before.Records[commonKey]
			if !reflect.DeepEqual(full.Result, delta.Result) || !reflect.DeepEqual(full.Derived, delta.Derived) ||
				!reflect.DeepEqual(full.Conflicts, delta.Conflicts) || !reflect.DeepEqual(full.Added, delta.Added) ||
				!reflect.DeepEqual(full.Updated, delta.Updated) || !reflect.DeepEqual(full.Deleted, delta.Deleted) || full.Branches != delta.Branches {
				t.Fatalf("different full and incremental logical plans for %q", choice)
			}
			if full.Branches != 1 || len(full.Result.Branches) != 1 || len(full.Result.Ignored) != 1 ||
				len(full.Result.Chats[rollbackChat].Messages) != 1 || full.Result.Records[exchange.Key{Entity: "reading_progress", ID: book}].Data != `{"page":2}` {
				t.Fatal("conflict fixture did not exercise branch, ignore, withdrawal and progress")
			}
			unlinked := full.Result.Records[exchange.Key{Entity: "notes", ID: book + ":kept-note"}]
			if unlinked.Data != `{"text":"keep me"}` {
				t.Fatal("deleting an inline chat did not preserve and unlink the note")
			}
			var branchID string
			for _, id := range full.Result.Branches {
				branchID = id
			}
			for id, record := range full.Result.Records {
				if id.Entity != "annotations" {
					continue
				}
				var pin struct {
					Session string `json:"sessionId"`
					Index   int    `json:"messageIndex"`
				}
				if err = json.Unmarshal([]byte(record.Data), &pin); err != nil {
					t.Fatal(err)
				}
				if pin.Index == 0 && pin.Session != "main" {
					t.Fatal("common message pin was rebound")
				}
			}
			replay, err := exchange.Merge(full.Result, other, exchange.Options{Choices: opt.Choices})
			if err != nil {
				t.Fatal(err)
			}
			for k, original := range full.Result.Records {
				if k.Entity == "annotations" && replay.Result.Records[k] != original {
					t.Fatal("replay rebound a bookmark pin")
				}
			}
			if replay.Branches != 0 || !maps.Equal(full.Result.Branches, replay.Result.Branches) {
				t.Fatalf("replay recreated chat branch %q", branchID)
			}
		}
	}
}
