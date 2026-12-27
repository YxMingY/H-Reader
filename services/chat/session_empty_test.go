package chat

import (
	"os"
	"testing"
)

func TestDeleteEmptySessionChecksPersistedMessages(t *testing.T) {
	isolatedAPIConfig(t)
	service := &ChatService{}
	empty, err := service.CreateSession("library", "", "Unsent draft")
	if err != nil {
		t.Fatal(err)
	}
	nonempty, err := service.CreateSession("library", "", "Saved session")
	if err != nil {
		t.Fatal(err)
	}
	scope, err := service.resolveScope("library", "")
	if err != nil {
		t.Fatal(err)
	}
	saved, err := service.loadStoredSession(scope, nonempty.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	saved.Messages = []ChatMessageRecord{{NodeID: "a", Role: "user", Content: "Saved message"}}
	if err := service.persistSession(scope, saved); err != nil {
		t.Fatal(err)
	}
	deleted, err := service.DeleteEmptySession("library", "", nonempty.SessionID)
	if err != nil || deleted {
		t.Fatalf("saved session was discarded: deleted=%v, err=%v", deleted, err)
	}
	for i := 0; i < 2; i++ {
		deleted, err := service.DeleteEmptySession("library", "", empty.SessionID)
		if err != nil || !deleted {
			t.Fatalf("empty session cleanup failed: deleted=%v, err=%v", deleted, err)
		}
	}
	if err := scope.session(empty.SessionID).Load(&storedChatSession{}); !os.IsNotExist(err) {
		t.Fatalf("empty session still exists: %v", err)
	}
	sessions, err := (&ChatService{}).ListSessions("library", "")
	if err != nil || len(sessions) != 1 || sessions[0].SessionID != nonempty.SessionID {
		t.Fatalf("unexpected saved sessions: %+v, %v", sessions, err)
	}
}
