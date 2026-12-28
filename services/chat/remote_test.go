package chat

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"testing"
)

func TestLibraryChatIsolationAndRemoteBranch(t *testing.T) {
	isolatedAPIConfig(t)
	owner := &ChatService{}
	for _, lib := range []string{"", "a", "b"} {
		if _, err := owner.CreateSession("library", lib, lib); err != nil {
			t.Fatal(err)
		}
	}
	for _, lib := range []string{"", "a", "b"} {
		list, err := owner.ListSessions("library", lib)
		if err != nil || len(list) != 1 || list[0].LibraryID != lib {
			t.Fatal(list, err)
		}
	}
	enabled := true
	guest := &ChatService{Remote: &RemoteBridge{Call: func(ctx context.Context, peer string, r RemoteRequest, out any) error {
		if peer != "peer" {
			t.Fatal(peer)
		}
		v, err := ServeRemote(ctx, owner, r, func() bool { return enabled })
		if err != nil {
			return err
		}
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		return json.Unmarshal(data, out)
	}}}
	h, err := guest.CreateSession("library", "peer/a", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = owner.LoadSession("library", "b", h.SessionID); err == nil {
		t.Fatal("wrong library read")
	}
	if err = owner.DeleteSession("library", "b", h.SessionID); err == nil {
		t.Fatal("wrong library delete")
	}
	if err = guest.DeleteSession("library", "peer/a", h.SessionID); err == nil {
		t.Fatal("remote deletion")
	}
	scope, _ := guest.resolveScope("library", "peer/a")
	appendRound := func(parent string) (string, error) {
		id := uuid.NewString()
		pair := []ChatMessageRecord{{NodeID: id, ParentID: parent, Role: "user", Content: "q"}, {NodeID: id, ParentID: parent, Role: "assistant", Content: "a", PDFSources: []PDFSource{{ShelfID: "peer/a", BookID: "b1"}}}}
		return id, guest.remoteCall(scope, "append", h.SessionID, "", pair, new(bool))
	}
	root, err := appendRound("")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err = appendRound(root); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = appendRound("missing"); err == nil {
		t.Fatal("invalid parent")
	}
	if err = guest.UpdateSessionTitle("library", "peer/a", h.SessionID, "changed"); err != nil {
		t.Fatal(err)
	}
	d, err := guest.LoadSession("library", "peer/a", h.SessionID)
	if err != nil || len(d.TreeMessages) != 6 || d.Summary.Title != "changed" || d.TreeMessages[1].PDFSources[0].ShelfID != "peer/a" {
		t.Fatal(err, d)
	}
	local, err := owner.LoadSession("library", "a", h.SessionID)
	if err != nil || local.TreeMessages[1].PDFSources[0].ShelfID != "a" {
		t.Fatal(err, local)
	}
	enabled = false
	if _, err = guest.ListSessions("library", "peer/a"); err == nil {
		t.Fatal("revoked")
	}
}
