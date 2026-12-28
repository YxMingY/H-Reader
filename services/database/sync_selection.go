package database

import (
	"context"
	"database/sql"
	"errors"
)

const maxPlannedChanges = 100_000

var (
	ErrSyncOriginGap = errors.New("来源日志存在未补齐的序号")
	ErrSyncPlanLarge = errors.New("待比较变更数超过增量上限")
)

type PlannedChange struct {
	Change
	Sequence int64
	Session  string
}

// A legacy round may acknowledge changes whose preference records were omitted.
const ModelPreferencesTag = "capability:model-preferences"

type SyncSelection struct {
	NeedsModelPreferences bool
	Baseline              SyncBaseline
	Changes               []PlannedChange
	Pending               int64
}

func upgradeSyncRoutes(tx *sql.Tx) error {
	if _, err := tx.Exec(`ALTER TABLE change_log ADD COLUMN route_key TEXT NOT NULL DEFAULT '';
		PRAGMA user_version=5;`); err != nil {
		return err
	}
	return createChangeTriggers(tx, true, true)
}

// SelectSyncChanges uses the local insertion upper bound to pin what is
// visible, and source positions to identify what the peer has acknowledged.
// It never rewrites origins or checkpoints. Unknown gaps require reconciliation.
func SelectSyncChanges(ctx context.Context, local, peer, scope string, upper Version) (SyncSelection, error) {
	if local == "" || peer == "" || local == peer || scope != FullSyncScope {
		return SyncSelection{}, ErrSyncBaselineUnavailable
	}
	store, err := Current()
	if err != nil {
		return SyncSelection{}, err
	}
	tx, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return SyncSelection{}, err
	}
	defer tx.Rollback()
	var device, epoch string
	var sequence int64
	if err := tx.QueryRowContext(ctx, `SELECT devices.id,epoch,(SELECT coalesce(max(seq),0) FROM change_log)
		FROM devices CROSS JOIN sync_profile WHERE local=1 AND sync_profile.id=1`).Scan(&device, &epoch, &sequence); err != nil {
		return SyncSelection{}, err
	}
	if device != upper.Device || epoch != upper.Epoch || sequence != upper.Sequence {
		return SyncSelection{}, ErrPreviewStale
	}
	baseline, err := readSyncBaseline(ctx, tx, local, peer, scope, upper)
	if err != nil {
		return SyncSelection{}, err
	}
	selection := SyncSelection{Baseline: baseline}
	if err := tx.QueryRowContext(ctx, `SELECT CASE
        WHEN EXISTS(SELECT 1 FROM sync_configuration WHERE local_id=? AND peer_id=? AND record_id=?) THEN 0
        ELSE EXISTS(SELECT 1 FROM change_log WHERE entity='settings' AND record_id GLOB 'api:preference:*') END`, local, peer, ModelPreferencesTag).Scan(&selection.NeedsModelPreferences); err != nil {
		return SyncSelection{}, err
	}
	next := map[string]int64{}
	for source, cursor := range baseline.Acknowledged {
		if cursor.Continuous > 0 {
			var tip string
			err := tx.QueryRowContext(ctx, `SELECT change_id FROM change_log WHERE device_id=? AND origin_seq=? AND seq<=?`,
				source, cursor.Continuous, baseline.LocalSeq).Scan(&tip)
			if errors.Is(err, sql.ErrNoRows) || err == nil && tip != cursor.Tip {
				return SyncSelection{}, ErrSyncBaselineUnavailable
			}
			if err != nil {
				return SyncSelection{}, err
			}
		}
		next[source] = cursor.Continuous
		for _, gap := range cursor.Gaps {
			if gap.Reason == "configuration" {
				selection.Pending += gap.Through - gap.From + 1
			}
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT c.seq,c.change_id,c.device_id,c.origin_seq,c.entity,c.record_id,c.operation,c.changed_ms,
		coalesce(nullif(c.route_key,''),m.session_key,r.session_key,'')
		FROM change_log c
		LEFT JOIN sync_cursors sc ON sc.local_id=? AND sc.peer_id=? AND sc.direction='acknowledged' AND sc.origin_id=c.device_id
		LEFT JOIN chat_messages m ON c.entity='chat_messages' AND m.id=c.record_id
		LEFT JOIN chat_rollbacks r ON c.entity='chat_rollbacks' AND r.id=c.record_id
		WHERE c.seq<=? AND (c.seq>? OR c.origin_seq>coalesce(sc.continuous,0))
		ORDER BY c.device_id,c.origin_seq`, local, peer, upper.Sequence, baseline.LocalSeq)
	if err != nil {
		return SyncSelection{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var change PlannedChange
		if err = rows.Scan(&change.Sequence, &change.ID, &change.Device, &change.OriginSeq, &change.Entity,
			&change.Record, &change.Operation, &change.ChangedMS, &change.Session); err != nil {
			return SyncSelection{}, err
		}
		cursor := baseline.Acknowledged[change.Device]
		if coversSyncPosition(baseline.Received[change.Device], change.OriginSeq) ||
			change.Sequence <= baseline.LocalSeq && observedSyncPosition(cursor, change.OriginSeq) {
			if change.OriginSeq == next[change.Device]+1 {
				next[change.Device] = change.OriginSeq
			}
			continue
		}
		if change.OriginSeq > cursor.Continuous {
			if change.OriginSeq != next[change.Device]+1 {
				return SyncSelection{}, ErrSyncOriginGap
			}
			next[change.Device] = change.OriginSeq
			if change.Entity == "settings" && change.Sequence <= baseline.LocalSeq && pendingConfiguration(cursor, change.OriginSeq) {
				continue
			}
		}
		if len(selection.Changes) >= maxPlannedChanges {
			return SyncSelection{}, ErrSyncPlanLarge
		}
		selection.Changes = append(selection.Changes, change)
	}
	if err := rows.Err(); err != nil {
		return SyncSelection{}, err
	}
	for source, cursor := range baseline.Acknowledged {
		for _, gap := range cursor.Gaps {
			if gap.Reason != "configuration" && gap.Reason != "observed" && next[source] < gap.Through {
				return SyncSelection{}, ErrSyncOriginGap
			}
		}
	}
	return selection, nil
}

func pendingConfiguration(cursor SyncCursor, index int64) bool {
	for _, gap := range cursor.Gaps {
		if gap.From > index {
			return false
		}
		if gap.Through >= index {
			return gap.Reason == "configuration"
		}
	}
	return false
}

func coversSyncPosition(cursor SyncCursor, sequence int64) bool {
	return sequence <= cursor.Continuous || observedSyncPosition(cursor, sequence)
}

func observedSyncPosition(cursor SyncCursor, sequence int64) bool {
	for _, gap := range cursor.Gaps {
		if gap.From > sequence {
			break
		}
		if sequence <= gap.Through && gap.Reason == "observed" {
			return true
		}
	}
	return false
}
