package syncer

import (
	"context"
	"errors"
	"sync"
	"time"

	"hreader/services/database"
	"hreader/services/network"
)

type syncTrigger uint8

const (
	contentCommitted syncTrigger = iota
	progressCommitted
	configurationCommitted
	readingClosed
	peerConnected
	settingChanged
	retryWork
	periodicCheck
	triggerCount
)

const syncMaximumDelay = 5 * time.Second

var syncDebounce = [triggerCount]time.Duration{
	contentCommitted: 500 * time.Millisecond,
	// The reader already waits two seconds before saving the page.
	progressCommitted:      500 * time.Millisecond,
	configurationCommitted: time.Second,
}

type AutomaticNotice struct {
	Peer           string
	Pending        int
	PendingUnknown bool
}

type automaticTrace struct {
	peer            string
	reasons         uint16
	wait            time.Duration
	result          WriteResult
	preview         Diagnostics
	transfer        network.TransferStats
	err             error
	checkAgain      bool
	incrementalOnly bool
}

type scheduledSync struct {
	due   [triggerCount]time.Time
	first time.Time
}

func (q *scheduledSync) offer(now time.Time, reason syncTrigger, delay time.Duration) {
	if q.first.IsZero() {
		q.first = now
	}
	q.due[reason] = now.Add(delay)
}

func (q *scheduledSync) earliest() time.Time {
	var next time.Time
	for _, due := range q.due {
		if !due.IsZero() && (next.IsZero() || due.Before(next)) {
			next = due
		}
	}
	if limit := q.first.Add(syncMaximumDelay); !next.IsZero() && !q.due[retryWork].Equal(next) && limit.Before(next) {
		next = limit
	}
	return next
}

func (q *scheduledSync) consume(now time.Time, peer string) automaticTrace {
	trace := automaticTrace{peer: peer, wait: now.Sub(q.first)}
	for reason, due := range q.due {
		if !due.IsZero() {
			trace.reasons |= 1 << reason
		}
	}
	*q = scheduledSync{}
	return trace
}

type automaticAttempt struct {
	cancel          context.CancelFunc
	started         bool
	settingsVersion uint64
	trace           automaticTrace
}

type automaticAttemptKey struct{}

// Once the checked transport authorizes a commit, stop leaving it on the
// cancellable preparation path. A disconnected connection still ends the RPC.
func markAutomaticCommit(ctx context.Context) error {
	if enter, ok := ctx.Value(automaticAttemptKey{}).(func() error); ok {
		return enter()
	}
	return ctx.Err()
}

type peerSchedule struct {
	ch                    *network.Channel
	ctx                   context.Context
	cancel                context.CancelFunc
	wake                  chan struct{}
	queue                 scheduledSync
	nextPoll              time.Time
	attempt               *automaticAttempt
	enabled               bool
	settingsVersion       uint64
	failures              int
	pauseUntil            time.Time
	retryIncremental      bool
	notice                *AutomaticNotice
	noticeSince, noticeAt time.Time
}

type AutomaticScheduler struct {
	service       *Service
	mu            sync.Mutex
	ctx           context.Context
	stop          context.CancelFunc
	wg            sync.WaitGroup
	pairs         map[string]*peerSchedule
	unsubscribe   func()
	checkInterval time.Duration
	notice        func(AutomaticNotice)
	observe       func(automaticTrace)
	execute       func(context.Context, *network.Channel, bool, *automaticTrace) (bool, error)
}

// StartAutomaticSync is called before accepting any network connections.
// A zero check interval disables periodic cursor checks.
func (s *Service) StartAutomaticSync(checkInterval time.Duration, notice func(AutomaticNotice)) *AutomaticScheduler {
	ctx, stop := context.WithCancel(context.Background())
	a := &AutomaticScheduler{service: s, ctx: ctx, stop: stop, pairs: map[string]*peerSchedule{}, checkInterval: checkInterval, notice: notice}
	a.execute = a.runRound
	a.unsubscribe = database.OnCommittedChanges(a.committed)
	s.automatic = a
	return a
}

func (a *AutomaticScheduler) Close() {
	a.mu.Lock()
	a.stop()
	for _, pair := range a.pairs {
		pair.cancel()
	}
	a.mu.Unlock()
	a.unsubscribe()
	a.wg.Wait()
}

func (a *AutomaticScheduler) Connected(ctx context.Context, ch *network.Channel) {
	if !ch.AutoAllowed() || !defaultSyncCapable(ch) {
		return
	}
	_, peer := ch.PeerIdentities()
	pairCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	a.mu.Lock()
	if a.ctx.Err() != nil {
		a.mu.Unlock()
		return
	}
	if old := a.pairs[peer]; old != nil {
		old.cancel()
	}
	pair := &peerSchedule{ch: ch, ctx: pairCtx, cancel: cancel, wake: make(chan struct{}, 1)}
	pair.queue.offer(time.Now(), peerConnected, 0)
	a.pairs[peer] = pair
	a.wg.Add(1)
	a.mu.Unlock()
	defer a.wg.Done()
	defer a.service.discardChannelPreviews(ch)
	defer func() {
		a.mu.Lock()
		if a.pairs[peer] == pair {
			delete(a.pairs, peer)
		}
		a.mu.Unlock()
	}()
	a.work(pair)
}

func signalSchedule(pair *peerSchedule) {
	select {
	case pair.wake <- struct{}{}:
	default:
	}
}

func (a *AutomaticScheduler) committed(change database.CommittedChanges) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	changes := [triggerCount]bool{
		contentCommitted: change.Content || change.AnswerReleased, progressCommitted: change.Progress,
		configurationCommitted: change.Configuration, readingClosed: change.ReadingClosed,
	}
	for id, pair := range a.pairs {
		if change.Restored {
			a.stopPreparation(pair)
			pair.queue.offer(now, settingChanged, 0)
			signalSchedule(pair)
			continue
		}
		if !pair.enabled {
			continue
		}
		categories := changes
		if id == change.FromPeer {
			categories = [triggerCount]bool{
				contentCommitted: change.Derived.Content, progressCommitted: change.Derived.Progress,
				configurationCommitted: change.Derived.Configuration,
			}
		}
		for reason, present := range categories {
			if present {
				pair.queue.offer(now, syncTrigger(reason), syncDebounce[reason])
			}
		}
		signalSchedule(pair)
	}
}

func (a *AutomaticScheduler) stopPreparation(pair *peerSchedule) {
	pair.settingsVersion++
	pair.enabled = false
	pair.queue = scheduledSync{}
	pair.nextPoll = time.Time{}
	pair.failures = 0
	pair.pauseUntil = time.Time{}
	if pair.attempt != nil && !pair.attempt.started {
		pair.attempt.cancel()
	}
}

// SettingClosed runs after the lower-level pairing lock has made close durable.
func (a *AutomaticScheduler) SettingClosed(ch *network.Channel) {
	a.setting(ch, false)
}

func (a *AutomaticScheduler) setting(ch *network.Channel, enabled bool) {
	_, id := ch.PeerIdentities()
	a.mu.Lock()
	defer a.mu.Unlock()
	if pair := a.pairs[id]; pair != nil && pair.ch == ch {
		if !enabled {
			a.stopPreparation(pair)
		}
		pair.queue.offer(time.Now(), settingChanged, 0)
		signalSchedule(pair)
	}
}

func (a *AutomaticScheduler) remoteSetting(ch *network.Channel, local, remote database.SyncDefault) {
	_, id := ch.PeerIdentities()
	a.mu.Lock()
	defer a.mu.Unlock()
	pair := a.pairs[id]
	if pair == nil || pair.ch != ch {
		return
	}
	agreed := defaultSyncAgreed(local, remote)
	if local.ConfirmedRound == "" && pair.enabled {
		a.stopPreparation(pair)
		pair.queue.offer(time.Now(), settingChanged, 0)
		signalSchedule(pair)
	} else if agreed && !pair.enabled {
		pair.enabled = true
		pair.queue.offer(time.Now(), settingChanged, 0)
		signalSchedule(pair)
	}
}

func (a *AutomaticScheduler) pausePreparation(ch *network.Channel) {
	_, id := ch.PeerIdentities()
	a.mu.Lock()
	defer a.mu.Unlock()
	if pair := a.pairs[id]; pair != nil && pair.ch == ch && pair.attempt != nil && !pair.attempt.started {
		pair.attempt.cancel()
		if pair.enabled {
			pair.queue.offer(time.Now(), retryWork, 500*time.Millisecond)
		}
	}
}

func peerID(ch *network.Channel) string {
	if ch == nil {
		return ""
	}
	_, id := ch.PeerIdentities()
	return id
}

func (a *AutomaticScheduler) work(pair *peerSchedule) {
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for pair.ctx.Err() == nil {
		a.mu.Lock()
		now := time.Now()
		if pair.enabled && !pair.nextPoll.IsZero() && !pair.nextPoll.After(now) {
			pair.queue.offer(now, periodicCheck, 0)
			pair.nextPoll = time.Time{}
		}
		if pair.notice != nil && !pair.noticeAt.After(now) {
			notice := *pair.notice
			pair.notice = nil
			a.mu.Unlock()
			if a.notice != nil {
				a.notice(notice)
			}
			continue
		}
		due := pair.queue.earliest()
		if !due.IsZero() && pair.pauseUntil.After(due) {
			due = pair.pauseUntil
		}
		if !due.IsZero() && !due.After(now) {
			attemptCtx, cancel := context.WithCancel(pair.ctx)
			attempt := &automaticAttempt{cancel: cancel, settingsVersion: pair.settingsVersion, trace: pair.queue.consume(now, peerID(pair.ch))}
			pair.attempt = attempt
			reasons := attempt.trace.reasons
			attempt.trace.incrementalOnly = reasons&^(1<<retryWork|1<<periodicCheck) == 0 &&
				(reasons&(1<<periodicCheck) != 0 || pair.retryIncremental)
			a.mu.Unlock()
			ctx := context.WithValue(attemptCtx, automaticAttemptKey{}, func() error {
				a.mu.Lock()
				defer a.mu.Unlock()
				if err := attemptCtx.Err(); err != nil {
					return err
				}
				attempt.started = true
				return nil
			})
			enabled, err := a.execute(ctx, pair.ch, attempt.trace.incrementalOnly, &attempt.trace)
			cancel()
			attempt.trace.err = err
			if a.observe != nil {
				a.observe(attempt.trace)
			}
			a.finishAttempt(pair, attempt, enabled, err)
			continue
		}
		for _, candidate := range []time.Time{pair.nextPoll, pair.noticeAt} {
			if candidate == pair.noticeAt && pair.notice == nil {
				continue
			}
			if !candidate.IsZero() && (due.IsZero() || candidate.Before(due)) {
				due = candidate
			}
		}
		a.mu.Unlock()
		var tick <-chan time.Time
		if !due.IsZero() {
			timer.Reset(max(0, time.Until(due)))
			tick = timer.C
		} else {
			timer.Stop()
		}
		select {
		case <-pair.ctx.Done():
			return
		case <-pair.wake:
		case <-tick:
		}
	}
}

func (a *AutomaticScheduler) finishAttempt(pair *peerSchedule, attempt *automaticAttempt, enabled bool, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	pair.attempt = nil
	if pair.ctx.Err() != nil {
		return
	}
	now := time.Now()
	if attempt.settingsVersion != pair.settingsVersion {
		return
	}
	if err == nil {
		pair.enabled = enabled
		pair.failures = 0
		pair.pauseUntil = time.Time{}
		if attempt.trace.checkAgain {
			pair.queue.offer(now, settingChanged, 0)
		}
	} else if !errors.Is(err, context.Canceled) {
		pair.enabled = pair.enabled || enabled
		pair.failures++
		if pair.failures <= 6 {
			base := 250 * time.Millisecond
			if errors.Is(err, database.ErrSyncRoundBusy) {
				base = time.Second
			}
			delay := min(base*time.Duration(1<<(pair.failures-1)), 30*time.Second)
			pair.pauseUntil = now.Add(delay)
			pair.retryIncremental = attempt.trace.incrementalOnly
			pair.queue.offer(now, retryWork, delay)
		}
	}
	if pair.enabled && a.checkInterval > 0 && pair.nextPoll.IsZero() {
		pair.nextPoll = now.Add(a.checkInterval)
	}
	if !pair.enabled {
		pair.nextPoll = time.Time{}
	}
}

func (a *AutomaticScheduler) completed(ch *network.Channel, result WriteResult, pendingBefore int, pendingKnown bool) {
	if result.Local != database.RoundConfirmed || result.Peer != database.RoundConfirmed ||
		(!result.Changed && !result.PendingUnknown && (!pendingKnown || pendingBefore == result.Pending)) {
		return
	}
	_, id := ch.PeerIdentities()
	a.mu.Lock()
	defer a.mu.Unlock()
	if pair := a.pairs[id]; pair != nil && pair.ch == ch {
		now := time.Now()
		if pair.notice == nil {
			pair.noticeSince = now
		}
		pair.noticeAt = minTime(now.Add(750*time.Millisecond), pair.noticeSince.Add(2*time.Second))
		pair.notice = &AutomaticNotice{Peer: id, Pending: result.Pending, PendingUnknown: result.PendingUnknown}
		signalSchedule(pair)
	}
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func (a *AutomaticScheduler) manualReleased(ch *network.Channel) {
	_, id := ch.PeerIdentities()
	a.mu.Lock()
	defer a.mu.Unlock()
	if pair := a.pairs[id]; pair != nil && pair.ch == ch && pair.enabled {
		pair.pauseUntil = time.Time{}
		pair.failures = 0
		pair.queue.offer(time.Now(), settingChanged, 0)
		signalSchedule(pair)
	}
}

func (a *AutomaticScheduler) recordPermission(ch *network.Channel, enabled bool) {
	_, id := ch.PeerIdentities()
	a.mu.Lock()
	defer a.mu.Unlock()
	if pair := a.pairs[id]; pair != nil && pair.ch == ch && pair.attempt != nil &&
		pair.attempt.settingsVersion == pair.settingsVersion {
		pair.enabled = enabled
		if !enabled {
			pair.nextPoll = time.Time{}
		}
	}
}

func (a *AutomaticScheduler) SetCheckInterval(interval time.Duration) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.checkInterval = interval
	now := time.Now()
	for _, pair := range a.pairs {
		pair.nextPoll = time.Time{}
		pair.queue.due[periodicCheck] = time.Time{}
		if interval > 0 && pair.enabled {
			pair.nextPoll = now.Add(interval)
		}
		signalSchedule(pair)
	}
}
