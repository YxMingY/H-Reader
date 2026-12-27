package syncer

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"hreader/services/database"
	"hreader/services/exchange"
	"hreader/services/network"
)

func TestWriteTreeValidation(t *testing.T) {
	const id = "chat::s"
	key := exchange.Key{Entity: "chat_sessions", ID: id}
	s := exchange.NewState()
	row := exchange.Message{ID: database.TreeMessageID(id, "root", "user"), Data: `{"role":"user","nodeId":"root"}`}
	row.Version = database.Change{Device: "peer", OriginSeq: 2, Operation: "insert", ID: "row", Entity: "chat_messages", Record: row.ID}
	header := exchange.Record{Data: `{"session_id":"s","treeVersion":1,"stateTip":"root"}`,
		Version: database.Change{Device: "peer", OriginSeq: 1, Operation: "insert", ID: "header", Entity: key.Entity, Record: id}}
	s.Chats[id] = exchange.History{State: "{}", Messages: []exchange.Message{row}}
	s.Records[key] = header
	if err := validateWriteRecords(s, nil); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		`{"session_id":"s","treeVersion":2}`,
		`{"session_id":"s","treeVersion":1}`,
		`{"session_id":"s","treeVersion":1,"stateTip":"unknown"}`,
		`{"session_id":"s"}`,
	} {
		header.Data = bad
		s.Records[key] = header
		if validateWriteRecords(s, nil) == nil {
			t.Errorf("accepted invalid header %s", bad)
		}
	}
}

func TestRejectLegacyWriteProtocol(t *testing.T) {
	svc := New()
	if _, err := svc.Handle(t.Context(), nil, "write.plan", []byte("{}")); !errors.Is(err, network.ErrSyncWriteUnavailable) {
		t.Fatal(err)
	}
	if writeProof(writeRequest{}) == writeProof(writeRequest{Offer: writeOffer{Protocol: writeProtocol}}) {
		t.Fatal("plan proof does not bind the protocol version")
	}
}

func TestTreeWriteVersionGateAcrossDevices(t *testing.T) {
	for _, fault := range []string{"old-responder", "old-request", "wrong-version"} {
		t.Run(fault, func(t *testing.T) {
			a, b, peer, _, _ := pairedPreviewFixtures(t, false, "HREADER_SYNC_QA_TREE_PROTOCOL="+fault)
			a.ask(t, fixtureRequest{Action: "fork-pin", Token: "sender"})
			b.ask(t, fixtureRequest{Action: "fork-pin", Token: "receiver"})
			clocks := func() []fixtureClocks {
				return []fixtureClocks{a.ask(t, fixtureRequest{Action: "clock"}).Clocks, b.ask(t, fixtureRequest{Action: "clock"}).Clocks}
			}
			before := clocks()
			p := a.ask(t, fixtureRequest{Action: "preview", ID: peer}).Preview
			if r := a.try(t, fixtureRequest{Action: "confirm", ID: peer, Token: p.Confirmation}); r.Error == "" || r.Write.ID != "" {
				t.Fatal("accepted incompatible plan", r)
			}
			if !reflect.DeepEqual(before, clocks()) {
				t.Fatal("incompatible plan changed device clocks")
			}
			for _, device := range []fixtureDevice{a, b} {
				if n := device.ask(t, fixtureRequest{Action: "shared-message-count"}).Notes; n != 6 {
					t.Fatal("changed tree", n)
				}
			}
		})
	}
}

func TestMixedTreeDevices(t *testing.T) {
	aRoot, bRoot := makePreviewFixtureProfiles(t, false)
	session := database.Session{Book: peerTestBook, ID: "mixed"}
	// Both devices have a common pair. Only one device has migrated when
	// they reconnect. The other has a different answer and a local image.
	for i, root := range []string{aRoot, bRoot} {
		if err := database.Open(root, false); err != nil {
			t.Fatal(err)
		}
		answer := []string{"left", "right"}[i]
		last := map[string]any{"role": "user", "content": "different answers"}
		if i == 1 {
			last["attachments"] = []string{"data:image/jpeg;base64,/9j/2Q=="}
		}
		doc := map[string]any{"session_id": session.ID, "messages": []any{
			map[string]string{"role": "user", "content": "Q"}, map[string]string{"role": "assistant", "content": "A"},
			last, map[string]string{"role": "assistant", "content": answer},
		}, "llm_state_json": `{"side":"` + answer + `"}`}
		if err := session.SaveWithPins(doc, nil, []map[string]any{{"sessionId": session.ID, "messageIndex": 3, "id": answer, "pageNum": 1}}); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if err := database.MigrateConversationTrees(peerTestBook); err != nil {
				t.Fatal(err)
			}
		}
		if err := database.Close(); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	t.Cleanup(cancel)
	a, b := startPreviewFixture(t, ctx, aRoot), startPreviewFixture(t, ctx, bRoot)
	pa, pb := connectWriteFixtures(t, ctx, a, b)
	for i, d := range []fixtureDevice{a, b, a, b} {
		id := []string{pa, pb}[i%2]
		p := d.ask(t, fixtureRequest{Action: "preview", ID: id}).Preview
		if i > 1 && (p.Local.ByType["chat_sessions"].Updated != 0 || p.Remote.ByType["chat_sessions"].Updated != 0) {
			t.Fatal("tree not stable", p)
		}
		d.ask(t, fixtureRequest{Action: "confirm", ID: id, Token: p.Confirmation})
	}
	a.stop()
	b.stop()
	var prior []map[string]any
	for _, root := range []string{aRoot, bRoot} {
		if err := database.Open(root, false); err != nil {
			t.Fatal(err)
		}
		var got struct {
			TreeVersion int
			StateTip    string
			Messages    []map[string]any
			Cache       string `json:"llm_state_json"`
		}
		if err := session.Load(&got); err != nil {
			t.Fatal(err)
		}
		if got.TreeVersion != 1 || len(got.Messages) != 6 || got.Messages[2]["parentId"] != got.Messages[0]["nodeId"] || got.Messages[4]["parentId"] != got.Messages[0]["nodeId"] {
			t.Fatal("wrong family after sync", got)
		}
		if prior != nil && !reflect.DeepEqual(prior, got.Messages) {
			t.Fatal("devices disagree on the merged nodes")
		}
		prior = got.Messages
		pins, err := database.Records[struct{ ID, SessionID, NodeID string }](database.Annotations, peerTestBook)
		if err != nil || len(pins) != 2 {
			t.Fatalf("missing mixed pins: %+v, %v", pins, err)
		}
		byAnswer := map[string]string{}
		for _, pin := range pins {
			if pin.SessionID != session.ID {
				t.Fatal("wrong pin session", pin)
			}
			byAnswer[pin.ID] = pin.NodeID
		}
		foundCache, foundImage := false, false
		for _, i := range []int{3, 5} {
			msg := got.Messages[i]
			if byAnswer[msg["content"].(string)] != msg["nodeId"] {
				t.Fatal("wrong migrated pin", pins, msg)
			}
			if msg["nodeId"] == got.StateTip && got.Cache == `{"side":"`+msg["content"].(string)+`"}` {
				foundCache = true
			}
			if msg["content"] == "right" && reflect.DeepEqual(got.Messages[i-1]["attachments"], []any{"data:image/jpeg;base64,/9j/2Q=="}) {
				foundImage = true
			}
		}
		if !foundCache || !foundImage {
			t.Fatal("cache or asset detached", got)
		}
		if err := database.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTreeConcurrentDeleteAcrossDevices(t *testing.T) {
	a, b, pa, pb, seed := pairedPreviewFixtures(t, false)
	seed()
	a.ask(t, fixtureRequest{Action: "tree-delete"})
	b.ask(t, fixtureRequest{Action: "tree-offline-child"})
	for i, d := range []fixtureDevice{a, b, a} {
		id := []string{pa, pb}[i%2]
		p := d.ask(t, fixtureRequest{Action: "preview", ID: id}).Preview
		d.ask(t, fixtureRequest{Action: "confirm", ID: id, Token: p.Confirmation})
		for _, peer := range []fixtureDevice{a, b} {
			got := peer.ask(t, fixtureRequest{Action: "business"}).Business
			if got.Sessions != 1 || got.Pins != 1 || got.LinkedPins != 1 {
				t.Fatalf("pin linked to deleted parent or missing from child: %+v", got)
			}
		}
	}
	a.stop()
	b.stop()
	for _, root := range []string{a.root, b.root} {
		if err := database.Open(root, false); err != nil {
			t.Fatal(err)
		}
		var got struct {
			Messages []struct {
				NodeID, ParentID string
				Deleted          bool
				ReadingPage      int
			}
			StateTip string
			Cache    string `json:"llm_state_json"`
		}
		if err := (database.Session{Book: peerTestBook, ID: "shared-session"}).Load(&got); err != nil {
			t.Fatal(err)
		}
		if err := database.Close(); err != nil {
			t.Fatal(err)
		}
		if len(got.Messages) != 6 || !got.Messages[4].Deleted || got.Messages[5].Deleted || got.Messages[5].ParentID != "base-4" || got.Messages[5].ReadingPage != 7 || got.StateTip != "" || got.Cache != "" {
			t.Fatalf("bad tombstone or cache: %+v", got)
		}
	}
}
