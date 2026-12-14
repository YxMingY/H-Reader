package database

import (
	"errors"
	"sync"
)

var ErrSyncSessionActive = errors.New("受影响的会话正在回答，请等回答保存后重新核对")

var sessionActivity = struct {
	sync.Mutex
	active map[string]bool
}{active: map[string]bool{}}

// BeginActivity protects an in-progress answer from a concurrent sync commit.
func (s Session) BeginActivity() (func(), error) {
	return ReserveSyncSessions([]string{s.key()})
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
