package syncer

import (
	"context"
	"errors"
	"time"

	"hreader/services/database"
	"hreader/services/network"
)

func (a *AutomaticScheduler) runRound(ctx context.Context, ch *network.Channel, onlyIncremental bool, trace *automaticTrace) (bool, error) {
	beforeTraffic := ch.TransferStats()
	defer func() {
		after := ch.TransferStats()
		trace.transfer = network.TransferStats{SentBytes: after.SentBytes - beforeTraffic.SentBytes, ReceivedBytes: after.ReceivedBytes - beforeTraffic.ReceivedBytes}
	}()
	local, peer, err := coordinateDefaultSync(ctx, ch)
	if err != nil {
		return false, err
	}
	enabled := ch.AutoAllowed() && defaultSyncAgreed(local, peer)
	a.recordPermission(ch, enabled)
	if a.service.hasManualWritePreview(ch) {
		return enabled, database.ErrSyncRoundBusy
	}
	round, err := database.LookupSyncRound(ctx, roundKey(ch, writeRef{}))
	switch {
	case err == nil:
		disk, err := readDiskWrite(round)
		if err != nil {
			return enabled, err
		}
		if !enabled && disk.Offer.Automatic == "" &&
			(disk.Offer.DefaultSync == nil || round.State != database.RoundCommitted) {
			// Leave manual preparation to the original confirmation flow.
			// A manual opt-in already committed here can finish its receipt.
			return false, nil
		}
		trace.result, err = a.service.ResumeWrite(ctx, ch)
		if err == nil {
			// A setting may have been confirmed by this recovery. Let a fresh
			// coordinated check take any newer changes in its own round.
			trace.checkAgain = true
		} else if errors.Is(err, database.ErrPreviewStale) {
			trace.checkAgain = enabled
			err = nil
		}
		return enabled, err
	case !errors.Is(err, database.ErrSyncRoundAbsent):
		return enabled, err
	case !enabled:
		return false, nil
	}
	result, err := a.service.automaticWriteWith(ctx, ch, local.ConfirmedRound, onlyIncremental, &trace.preview)
	trace.result = result
	return enabled, err
}

func (a *AutomaticScheduler) StorageReady() {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, pair := range a.pairs {
		pair.failures = 0
		pair.pauseUntil = time.Time{}
		pair.queue.offer(time.Now(), peerConnected, 0)
		signalSchedule(pair)
	}
}
