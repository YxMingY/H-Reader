package database

import (
	"errors"
	"sync"
)

var ErrSyncSessionActive = errors.New("受影响的会话正在回答，请等回答保存后重新核对")

var sessionActivity = struct {
	sync.Mutex
	active    map[string]bool
	answering map[string]bool
}{active: map[string]bool{}, answering: map[string]bool{}}

// BeginActivity protects an in-progress answer from a concurrent sync commit.
func (s Session) BeginActivity() (func(), error) {
	id := s.key()
	sessionActivity.Lock()
	defer sessionActivity.Unlock()
	if sessionActivity.active[id] {
		return nil, ErrSyncSessionActive
	}
	sessionActivity.active[id] = true
	sessionActivity.answering[id] = false
	return sync.OnceFunc(func() {
		sessionActivity.Lock()
		observed := sessionActivity.answering[id]
		delete(sessionActivity.answering, id)
		delete(sessionActivity.active, id)
		sessionActivity.Unlock()
		if observed {
			notifyAnswerReleased()
		}
	}), nil
}

// AnsweringSessions snapshots only model activity, never sync reservations.
// Once observed, even a cancelled answer without a save needs a fresh check.
func AnsweringSessions() []string {
	sessionActivity.Lock()
	defer sessionActivity.Unlock()
	var ids []string
	for id := range sessionActivity.answering {
		ids = append(ids, id)
		sessionActivity.answering[id] = true
	}
	return ids
}

// ReserveSyncSessions holds only affected chat sessions, independently of the
// database writer, while the two devices verify and apply the batch.
func ReserveSyncSessions(ids []string) (func(), error) {
	sessionActivity.Lock()
	defer sessionActivity.Unlock()
	for _, id := range ids {
		if sessionActivity.active[id] {
			return nil, ErrSyncSessionActive
		}
	}
	for _, id := range ids {
		sessionActivity.active[id] = true
	}
	return func() {
		sessionActivity.Lock()
		defer sessionActivity.Unlock()
		for _, id := range ids {
			delete(sessionActivity.active, id)
		}
	}, nil
}
