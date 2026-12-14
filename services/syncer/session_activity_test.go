package syncer

import (
	"testing"

	"hreader/services/exchange"
)

func TestDeferredSessionClosure(t *testing.T) {
	a, b := exchange.NewState(), exchange.NewState()
	for _, id := range []string{"chat:b:main", "chat:b:first", "chat:b:second", "inline:b:q", "chat:b:independent"} {
		a.Records[exchange.Key{Entity: "chat_sessions", ID: id}] = exchange.Record{}
		a.Chats[id] = exchange.History{}
	}
	a.Branches[exchange.Fork{Session: "chat:b:main"}] = "chat:b:first"
	b.Branches[exchange.Fork{Session: "chat:b:first"}] = "chat:b:second"
	pin := exchange.Key{Entity: "annotations", ID: "b:p"}
	note := exchange.Key{Entity: "notes", ID: "b:n"}
	free := exchange.Key{Entity: "notes", ID: "b:independent"}
	a.Records[pin] = exchange.Record{Data: `{"sessionId":"main"}`}
	b.Records[pin] = exchange.Record{} // Tombstone has no link of its own.
	b.Records[note] = exchange.Record{Data: `{"inlineConversationId":"q"}`}
	a.Records[free] = exchange.Record{Data: `{"text":"independent"}`}
	d, err := excludeSessions(a, b, []string{"chat:b:second", "inline:b:q"})
	if err != nil {
		t.Fatal(err)
	}
	if !d["annotations"][pin.ID] || !d["notes"][note.ID] || len(a.Branches)+len(b.Branches) != 0 || len(b.Records) != 0 || len(a.Records) != 2 || len(a.Chats) != 1 {
		t.Fatal("wrong dependency closure", d)
	}
	if _, ok := a.Chats["chat:b:independent"]; !ok {
		t.Fatal("independent session deferred")
	}
	if _, ok := a.Records[free]; !ok {
		t.Fatal("independent note deferred")
	}
}
