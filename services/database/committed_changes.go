package database

import (
	"database/sql"
	"sync"
)

// CommittedChanges describes the classes of portable data that changed in one
// transaction. A network import names the authenticated peer that sent it.
type CommittedChanges struct {
	Content, Progress, Configuration bool
	ReadingClosed, Restored          bool
	FromPeer                         string
}

var commitListeners = struct {
	sync.Mutex
	next  uint64
	items map[uint64]func(CommittedChanges)
}{items: map[uint64]func(CommittedChanges){}}

// OnCommittedChanges registers a post-commit listener. The listener should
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

type changeWatch struct {
	upper     int64
	listeners []func(CommittedChanges)
}

func watchCommittedChanges(tx *sql.Tx) changeWatch {
	commitListeners.Lock()
	listeners := make([]func(CommittedChanges), 0, len(commitListeners.items))
	for _, listener := range commitListeners.items {
		listeners = append(listeners, listener)
	}
	commitListeners.Unlock()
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
	rows, err := tx.Query("SELECT DISTINCT entity FROM change_log WHERE seq>?", w.upper)
	if err != nil {
		return func() {}
	}
	var book bool
	for rows.Next() {
		var entity string
		if rows.Scan(&entity) != nil {
			break
		}
		switch entity {
		case "reading_progress":
			change.Progress = true
		case "settings":
			change.Configuration = true
		case "books":
			book = true
		case "assets":
			// Assets are portable only via a committed chat reference.
		default:
			change.Content = true
		}
	}
	_ = rows.Close()
	change.Content = change.Content || book && !change.Progress
	return func() {
		if !change.Content && !change.Progress && !change.Configuration && !change.ReadingClosed && !change.Restored {
			return
		}
		for _, listener := range w.listeners {
			listener(change)
		}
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
