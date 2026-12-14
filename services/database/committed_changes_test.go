package database

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
)

func TestNotifyOnlyCommittedPortableChanges(t *testing.T) {
	openTest(t, t.TempDir(), true)
	var events []CommittedChanges
	stop := OnCommittedChanges(func(change CommittedChanges) { events = append(events, change) })
	defer stop()
	book := strings.Repeat("d", 40)
	wantErr := errors.New("synthetic rollback")
	err := runBusiness(func(_ *Store, tx *sql.Tx) error {
		if err := ensureBook(tx, book); err != nil {
			return err
		}
		return wantErr
	})
	if !errors.Is(err, wantErr) || len(events) != 0 {
		t.Fatal("failed transaction published an event")
	}
	if err := ChangeRecord(Notes, book, "qa", func([]byte) (any, error) { return map[string]string{"text": "synthetic"}, nil }); err != nil {
		t.Fatal(err)
	}
	reader, err := BeginReading(book, "Synthetic.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if err := TrackReadingPage(reader.Token, 9); err != nil {
		t.Fatal(err)
	}
	session := Session{Book: book, ID: "qa"}
	release, err := session.BeginActivity()
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if len(events) != 1 || !events[0].Content {
		t.Fatalf("uncommitted activity generated events: %+v", events)
	}
	if err := session.Save(map[string]any{"session_id": "qa", "messages": []any{map[string]string{"role": "assistant", "content": "synthetic answer"}}}); err != nil {
		t.Fatal(err)
	}
	if err := EndReading(reader.Token, -1); err != nil {
		t.Fatal(err)
	}
	if len(events) != 3 || !events[1].Content || !events[2].Progress || !events[2].ReadingClosed {
		t.Fatalf("missing committed changes: %+v", events)
	}
	page, err := Progress(book)
	if err != nil || page != 9 {
		t.Fatal("wrong final progress")
	}
}
