package syncer

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"hreader/services/database"
	"hreader/services/network"
)

func TestSchedulerDebouncesWithMaximumDelayAndStops(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		pair := &peerSchedule{ctx: ctx, cancel: stop, wake: make(chan struct{}, 1), enabled: true}
		runs := make(chan automaticTrace, 10)
		a := &AutomaticScheduler{pairs: map[string]*peerSchedule{"peer": pair}, observe: func(trace automaticTrace) { runs <- trace },
			execute: func(_ context.Context, _ *network.Channel, _ bool, _ *automaticTrace) (bool, error) { return true, nil }}
		go a.work(pair)
		a.committed(database.CommittedChanges{FromPeer: "peer", Content: true})
		time.Sleep(time.Second)
		synctest.Wait()
		if len(runs) != 0 {
			t.Fatal("a remote edit was scheduled back to its sender")
		}
		for range 12 {
			a.committed(database.CommittedChanges{Content: true})
			time.Sleep(400 * time.Millisecond)
			synctest.Wait()
			if len(runs) != 0 {
				t.Fatal("continuous entry fired before its maximum wait")
			}
		}
		a.committed(database.CommittedChanges{Content: true})
		time.Sleep(200 * time.Millisecond)
		synctest.Wait()
		if len(runs) != 1 {
			t.Fatalf("continuous entry did not fire at five seconds: %d", len(runs))
		}
		got := <-runs
		if got.wait != 5*time.Second || got.reasons != 1<<contentCommitted {
			t.Fatalf("wrong content batch: %+v", got)
		}
		a.committed(database.CommittedChanges{Configuration: true})
		time.Sleep(999 * time.Millisecond)
		synctest.Wait()
		if len(runs) != 0 {
			t.Fatal("configuration wait ended early")
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		if len(runs) != 1 || (<-runs).reasons != 1<<configurationCommitted {
			t.Fatal("configuration wait did not end")
		}
		a.committed(database.CommittedChanges{Progress: true})
		time.Sleep(499 * time.Millisecond)
		synctest.Wait()
		if len(runs) != 0 {
			t.Fatal("page was sent early")
		}
		a.committed(database.CommittedChanges{ReadingClosed: true})
		synctest.Wait()
		if len(runs) != 1 || (<-runs).reasons != (1<<readingClosed|1<<progressCommitted) {
			t.Fatal("book exit did not release final progress immediately")
		}
		a.committed(database.CommittedChanges{FromPeer: "peer", Content: true, Derived: database.ChangeKinds{Content: true}})
		time.Sleep(500 * time.Millisecond)
		synctest.Wait()
		if len(runs) != 1 || (<-runs).reasons != 1<<contentCommitted {
			t.Fatal("a new locally derived operation did not reach its relationship")
		}
		a.committed(database.CommittedChanges{Content: true})
		stop()
		time.Sleep(time.Minute)
		synctest.Wait()
		if len(runs) != 0 {
			t.Fatal("scheduler committed queued work after stop")
		}
	})
}

func TestSchedulerBackoffAndNotificationQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		pair := &peerSchedule{ctx: ctx, cancel: stop, wake: make(chan struct{}, 1), enabled: true}
		now := time.Now()
		pair.queue.offer(now, peerConnected, 0)
		var rounds []time.Duration
		results := make(chan AutomaticNotice, 2)
		a := &AutomaticScheduler{pairs: map[string]*peerSchedule{"peer": pair}, notice: func(n AutomaticNotice) { results <- n },
			execute: func(_ context.Context, _ *network.Channel, _ bool, _ *automaticTrace) (bool, error) {
				rounds = append(rounds, time.Since(now))
				return true, errors.New("synthetic retry")
			}}
		go a.work(pair)
		time.Sleep(time.Minute)
		synctest.Wait()
		want := []time.Duration{0, 250 * time.Millisecond, 750 * time.Millisecond, 1750 * time.Millisecond, 3750 * time.Millisecond, 7750 * time.Millisecond, 15750 * time.Millisecond}
		if len(rounds) != len(want) {
			t.Fatalf("unbounded retries: %v", rounds)
		}
		for i := range want {
			if rounds[i] != want[i] {
				t.Fatalf("retry %d was not backed off: %v", i, rounds)
			}
		}
		a.mu.Lock()
		pair.notice = &AutomaticNotice{Pending: 1}
		pair.noticeAt = time.Now().Add(750 * time.Millisecond)
		signalSchedule(pair)
		a.mu.Unlock()
		time.Sleep(500 * time.Millisecond)
		a.mu.Lock()
		pair.notice = &AutomaticNotice{PendingUnknown: true}
		pair.noticeAt = time.Now().Add(750 * time.Millisecond)
		signalSchedule(pair)
		a.mu.Unlock()
		time.Sleep(750 * time.Millisecond)
		synctest.Wait()
		if len(results) != 1 || !(<-results).PendingUnknown {
			t.Fatal("notification coalescing lost the newest pending state")
		}
		stop()
	})
}
