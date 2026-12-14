package database

import (
	"context"
	"database/sql"
	"errors"
)

type SyncDefault struct {
	LocalClose, PeerClose int64
	ConfirmedRound        string
}

type SyncDefaultIntent struct {
	SourceClose, TargetClose int64
}

func upgradeSyncDefault(tx *sql.Tx) error {
	_, err := tx.Exec(`
	CREATE TABLE sync_defaults (
	 local_id TEXT NOT NULL, peer_id TEXT NOT NULL, generation TEXT NOT NULL,
	 local_close INTEGER NOT NULL CHECK(local_close>=0), peer_close INTEGER NOT NULL CHECK(peer_close>=0),
	 confirmed_round TEXT NOT NULL,
	 PRIMARY KEY(local_id,peer_id,generation)
	);
	PRAGMA user_version=8;`)
	return err
}

type syncDefaultReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func readSyncDefault(ctx context.Context, db syncDefaultReader, key SyncRoundKey) (SyncDefault, error) {
	var value SyncDefault
	err := db.QueryRowContext(ctx, `SELECT local_close,peer_close,confirmed_round FROM sync_defaults
	 WHERE local_id=? AND peer_id=? AND generation=?`, key.Local, key.Peer, key.Generation).Scan(&value.LocalClose, &value.PeerClose, &value.ConfirmedRound)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return value, err
}

func ReadSyncDefault(ctx context.Context, key SyncRoundKey) (SyncDefault, error) {
	store, err := Current()
	if err != nil {
		return SyncDefault{}, err
	}
	return readSyncDefault(ctx, store.db, key)
}

func writeSyncDefault(ctx context.Context, tx *sql.Tx, key SyncRoundKey, state SyncDefault) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO sync_defaults VALUES(?,?,?,?,?,?)
	 ON CONFLICT(local_id,peer_id,generation) DO UPDATE SET local_close=excluded.local_close,
	  peer_close=excluded.peer_close,confirmed_round=excluded.confirmed_round`,
		key.Local, key.Peer, key.Generation, state.LocalClose, state.PeerClose, state.ConfirmedRound)
	return err
}

// CoordinateSyncDefault only accepts the authenticated peer's own close
// counter. An enable token can originate only inside ConfirmManualRound.
func CoordinateSyncDefault(ctx context.Context, key SyncRoundKey, peerClose int64, closeLocal bool) (state SyncDefault, err error) {
	if key.Local == "" || key.Peer == "" || key.Generation == "" || peerClose < 0 {
		return SyncDefault{}, ErrSyncRoundConflict
	}
	err = run(func(_ *Store, tx *sql.Tx) error {
		var err error
		state, err = readSyncDefault(ctx, tx, key)
		if err != nil {
			return err
		}
		if !closeLocal && peerClose <= state.PeerClose {
			return nil
		}
		if closeLocal {
			state.LocalClose++
		}
		state.PeerClose = max(state.PeerClose, peerClose)
		state.ConfirmedRound = ""
		return writeSyncDefault(ctx, tx, key, state)
	})
	return state, err
}

func confirmSyncDefault(ctx context.Context, tx *sql.Tx, key SyncRoundKey, initiator string, intent SyncDefaultIntent) error {
	state, err := readSyncDefault(ctx, tx, key)
	if err != nil {
		return err
	}
	local, peer := intent.SourceClose, intent.TargetClose
	if initiator != key.Local {
		local, peer = peer, local
	}
	if state.LocalClose != local || state.PeerClose != peer {
		return nil
	}
	state.ConfirmedRound = key.Manifest
	return writeSyncDefault(ctx, tx, key, state)
}
