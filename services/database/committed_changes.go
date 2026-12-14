package database

import (
	"database/sql"
	"sync"
)

// CommittedChanges signals portable data commits or the end of an observed
// answer that may now be reconciled, including cancellation without a save.
type CommittedChanges struct {
	Content, Progress, Configuration bool
	ReadingClosed, Restored          bool
	AnswerReleased                   bool
	FromPeer                         string
	// A merge can write a newly derived version owned by this device in
	// the same transaction as versions received from the other device.
	Derived ChangeKinds
}

type ChangeKinds struct {
	Content, Progress, Configuration bool
}

var commitListeners = struct {
	sync.Mutex
	next  uint64
	items map[uint64]func(CommittedChanges)
}{items: map[uint64]func(CommittedChanges){}}

// OnCommittedChanges registers a sync wake-up listener. The listener should
// enqueue its work without querying the database or waiting for a network call.
func OnCommittedChanges(listener func(CommittedChanges)) (unsubscribe func()) {
	commitListeners.Lock()
	commitListeners.next++
	id := commitListeners.next
	commitListeners.items[id] = listener
	commitListeners.Unlock()
	return func() {
		commitListeners.Lock()
		delete(commitListeners.items, id)
		commitListeners.Unlock()
	}
}

func snapshotListeners() []func(CommittedChanges) {
	commitListeners.Lock()
	listeners := make([]func(CommittedChanges), 0, len(commitListeners.items))
	for _, listener := range commitListeners.items {
		listeners = append(listeners, listener)
	}
	commitListeners.Unlock()
	return listeners
}

func notifyAnswerReleased() {
	for _, listener := range snapshotListeners() {
		listener(CommittedChanges{AnswerReleased: true})
	}
}

type changeWatch struct {
	upper     int64
	listeners []func(CommittedChanges)
}

func watchCommittedChanges(tx *sql.Tx) changeWatch {
	listeners := snapshotListeners()
	var upper int64
	if len(listeners) == 0 || tx.QueryRow("SELECT coalesce(max(seq),0) FROM change_log").Scan(&upper) != nil {
		return changeWatch{}
	}
	return changeWatch{upper: upper, listeners: listeners}
}

func (w changeWatch) collect(tx *sql.Tx, change CommittedChanges) func() {
	if len(w.listeners) == 0 {
		return func() {}
	}
	rows, err := tx.Query(`SELECT DISTINCT entity, device_id=(SELECT id FROM devices WHERE local=1)
	 FROM change_log WHERE seq>?`, w.upper)
	if err != nil {
		return func() {}
	}
	var all, derived ChangeKinds
	var book, derivedBook bool
	for rows.Next() {
		var entity string
		var owned bool
		if rows.Scan(&entity, &owned) != nil {
			break
		}
		if entity == "books" {
			book = true
			derivedBook = derivedBook || owned
			continue
		}
		classifyChange(&all, entity)
		if owned && change.FromPeer != "" {
			classifyChange(&derived, entity)
		}
	}
	_ = rows.Close()
	change.Content = all.Content || book && !all.Progress
	change.Progress = all.Progress
	change.Configuration = all.Configuration
	if change.FromPeer != "" {
		derived.Content = derived.Content || derivedBook && !derived.Progress
		change.Derived = derived
	}
	return func() {
		if !change.Content && !change.Progress && !change.Configuration && !change.ReadingClosed && !change.Restored {
			return
		}
		for _, listener := range w.listeners {
			listener(change)
		}
	}
}

func classifyChange(kinds *ChangeKinds, entity string) {
	switch entity {
	case "reading_progress":
		kinds.Progress = true
	case "settings":
		kinds.Configuration = true
	case "assets": // Assets are portable only via a committed chat reference.
	default:
		kinds.Content = true
	}
}

func runBusiness(fn func(*Store, *sql.Tx) error) error {
	store, err := Current()
	if err != nil {
		return err
	}
	var publish func()
	err = transaction(store.db, func(tx *sql.Tx) error {
		watch := watchCommittedChanges(tx)
		if err := fn(store, tx); err != nil {
			return err
		}
		publish = watch.collect(tx, CommittedChanges{})
		return nil
	})
	if err == nil {
		publish()
	}
	return err
}
