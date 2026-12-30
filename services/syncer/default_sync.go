package syncer

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"hreader/services/database"
	"hreader/services/network"
)

const defaultSyncWriteVersion = 2

type DefaultSyncStatus struct {
	Local, Peer    string
	Pending        int  `json:",omitempty"`
	PendingUnknown bool `json:",omitempty"`
}

var errDefaultSyncUnavailable = errors.New("当前设备连接无法核对默认同步设置")

func defaultSyncConnectionStatus(version int, generation string) string {
	if version < defaultSyncWriteVersion {
		return "unsupported"
	}
	if generation == "" {
		return "repair"
	}
	return ""
}

func defaultSyncCapable(ch *network.Channel) bool {
	return ch != nil && defaultSyncConnectionStatus(ch.WriteVersion(), ch.PairingGeneration()) == ""
}

func readDefaultSync(ctx context.Context, ch *network.Channel) (database.SyncDefault, error) {
	var local database.SyncDefault
	err := ch.WithWriteAuthorization(func() error {
		var err error
		local, err = database.ReadSyncDefault(ctx, roundKey(ch, writeRef{}))
		return err
	})
	return local, err
}

func coordinateDefaultSync(ctx context.Context, ch *network.Channel) (database.SyncDefault, database.SyncDefault, error) {
	if !defaultSyncCapable(ch) {
		return database.SyncDefault{}, database.SyncDefault{}, errDefaultSyncUnavailable
	}
	ctx, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	local, err := readDefaultSync(ctx, ch)
	if err != nil {
		return local, database.SyncDefault{}, err
	}
	var peer database.SyncDefault
	if err = ch.Call(ctx, "defaultSync.state", local, &peer); err != nil {
		return local, peer, err
	}
	if peer.LocalClose < 0 || peer.PeerClose < 0 {
		return local, peer, errDefaultSyncUnavailable
	}
	err = ch.WithWriteAuthorization(func() error {
		var err error
		local, err = database.CoordinateSyncDefault(ctx, roundKey(ch, writeRef{}), peer.LocalClose, false)
		return err
	})
	return local, peer, err
}

func (s *Service) serveDefaultSync(ctx context.Context, ch *network.Channel, data json.RawMessage) (database.SyncDefault, error) {
	var remote, local database.SyncDefault
	if !defaultSyncCapable(ch) || json.Unmarshal(data, &remote) != nil || remote.LocalClose < 0 {
		return local, errDefaultSyncUnavailable
	}
	err := ch.WithWriteAuthorization(func() error {
		var err error
		local, err = database.CoordinateSyncDefault(ctx, roundKey(ch, writeRef{}), remote.LocalClose, false)
		return err
	})
	if err != nil {
		return database.SyncDefault{}, errDefaultSyncUnavailable
	}
	if s.automatic != nil {
		s.automatic.remoteSetting(ch, local, remote)
	}
	return local, nil
}

func defaultSyncAgreed(local, peer database.SyncDefault) bool {
	return local.ConfirmedRound != "" && local.ConfirmedRound == peer.ConfirmedRound &&
		local.LocalClose == peer.PeerClose && local.PeerClose == peer.LocalClose
}

func DefaultSyncSetting(local database.SyncDefault) string {
	if local.ConfirmedRound != "" {
		return "pending"
	}
	return "off"
}

func (s *Service) DefaultSyncStatus(ctx context.Context, ch *network.Channel) DefaultSyncStatus {
	status := DefaultSyncStatus{Local: "unknown", Peer: "unknown"}
	if !ch.SyncAllowed() {
		status.PendingUnknown = true
		return status
	}
	count, countErr := database.ReadSyncPendingCount(ctx, roundKey(ch, writeRef{}))
	status.Pending, status.PendingUnknown = count, countErr != nil
	if unavailable := defaultSyncConnectionStatus(ch.WriteVersion(), ch.PairingGeneration()); unavailable != "" {
		status.Peer = unavailable
		if local, err := database.ReadSyncDefault(ctx, roundKey(ch, writeRef{})); err == nil {
			status.Local = DefaultSyncSetting(local)
		}
		return status
	}
	local, peer, err := coordinateDefaultSync(ctx, ch)
	if err != nil {
		// A failed read must not be presented as a confirmed local close.
		if current, readErr := readDefaultSync(ctx, ch); readErr == nil {
			status.Local = DefaultSyncSetting(current)
		}
		return status
	}
	status.Local = DefaultSyncSetting(local)
	status.Peer = DefaultSyncSetting(peer)
	if ch.AutoAllowed() && defaultSyncAgreed(local, peer) {
		status.Local, status.Peer = "on", "on"
	}
	return status
}

func (s *Service) CoordinateConnection(ctx context.Context, ch *network.Channel) {
	if !defaultSyncCapable(ch) {
		return
	}
	for _, delay := range []time.Duration{0, 200 * time.Millisecond, time.Second} {
		if delay > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
		}
		if _, _, err := coordinateDefaultSync(ctx, ch); err == nil {
			return
		}
	}
}

// The local close is already durable. Its notification may be queued behind
// the very preparation it invalidates. Reconnection also exchanges counters.
func (s *Service) NotifyDefaultSyncClosed(ch *network.Channel) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
		defer cancel()
		s.CoordinateConnection(ctx, ch)
	}()
}

// defaultSyncPermission fixes the user consent version for an automatic
// preparation. A later close or re-enable must invalidate the old permission.
func defaultSyncPermission(ctx context.Context, ch *network.Channel) (string, error) {
	if !ch.AutoAllowed() {
		return "", errDefaultSyncUnavailable
	}
	local, peer, err := coordinateDefaultSync(ctx, ch)
	if err != nil || !defaultSyncAgreed(local, peer) {
		return "", errDefaultSyncUnavailable
	}
	return local.ConfirmedRound, nil
}

// The caller must hold the channel's write authorization. Settings mutations
// and the transition to a new commit are ordered by the same pairing lock.
func requireDefaultSyncPermission(ctx context.Context, ch *network.Channel, manifest string) error {
	if !ch.AutoAllowed() {
		return errDefaultSyncUnavailable
	}
	if !defaultSyncCapable(ch) || manifest == "" {
		return errDefaultSyncUnavailable
	}
	value, err := database.ReadSyncDefault(ctx, roundKey(ch, writeRef{}))
	if err != nil || value.ConfirmedRound != manifest {
		return errDefaultSyncUnavailable
	}
	return nil
}
