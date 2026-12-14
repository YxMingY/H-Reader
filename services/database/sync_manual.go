package database

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
)

const (
	RoundPrepared  = "prepared"
	RoundCommitted = "committed"
	RoundConfirmed = "confirmed"
	RoundAbandoned = "abandoned"
)

var (
	ErrSyncRoundAbsent   = errors.New("没有可恢复的同步批次")
	ErrSyncRoundConflict = errors.New("同步批次或清单不符")
	ErrSyncRoundBusy     = errors.New("此设备有待恢复的同步批次")
)

type SyncRoundKey struct {
	Local, Peer, Scope, Generation, ID, Manifest string
}

type SyncRoundReceipt struct {
	Before, After   Version
	Sources         map[string]SyncCursor
	AttachmentBytes int64
}

type SyncRound struct {
	Key         SyncRoundKey
	Initiator   string
	Expected    string
	State       string
	Stage       string
	StageHash   string
	Receipt     SyncRoundReceipt
	PeerReceipt SyncRoundReceipt
}

const manualTable = `CREATE TABLE IF NOT EXISTS ignored_histories (session_key TEXT PRIMARY KEY, local_hash TEXT, other_hash TEXT);
CREATE TABLE sync_manual_rounds (
	local_id TEXT NOT NULL, peer_id TEXT NOT NULL, scope TEXT NOT NULL, generation TEXT NOT NULL,
	id TEXT NOT NULL, manifest TEXT NOT NULL, initiator TEXT NOT NULL, expected TEXT NOT NULL,
	state TEXT NOT NULL CHECK(state IN ('prepared','committed','confirmed','abandoned')),
	stage TEXT NOT NULL, stage_hash TEXT NOT NULL, receipt TEXT NOT NULL DEFAULT '{}', peer_receipt TEXT NOT NULL DEFAULT '{}',
	PRIMARY KEY(local_id,peer_id,scope,id)
);
CREATE UNIQUE INDEX sync_manual_active ON sync_manual_rounds(local_id,peer_id,scope)
	WHERE state='prepared' OR state='committed';
PRAGMA user_version=7;`

func upgradeManualSync(tx *sql.Tx) error {
	_, err := tx.Exec(manualTable)
	return err
}

const roundSelect = `SELECT generation,id,manifest,initiator,expected,state,stage,stage_hash,receipt,peer_receipt
	FROM sync_manual_rounds WHERE local_id=? AND peer_id=? AND scope=?`

func scanRound(row *sql.Row, key SyncRoundKey) (SyncRound, error) {
	result := SyncRound{Key: key}
	var receipt, peerReceipt []byte
	err := row.Scan(&result.Key.Generation, &result.Key.ID, &result.Key.Manifest, &result.Initiator,
		&result.Expected, &result.State, &result.Stage, &result.StageHash, &receipt, &peerReceipt)
	if errors.Is(err, sql.ErrNoRows) {
		return SyncRound{}, ErrSyncRoundAbsent
	}
	if err != nil {
		return SyncRound{}, err
	}
	if result.Key.Generation != key.Generation || key.ID != "" && result.Key != key {
		return SyncRound{}, ErrSyncRoundConflict
	}
	if err = json.Unmarshal(receipt, &result.Receipt); err != nil {
		return SyncRound{}, err
	}
	return result, json.Unmarshal(peerReceipt, &result.PeerReceipt)
}

func findRound(ctx context.Context, q querier, key SyncRoundKey) (SyncRound, error) {
	if key.ID == "" {
		return scanRound(q.QueryRowContext(ctx, roundSelect+" AND state IN ('prepared','committed')", key.Local, key.Peer, key.Scope), key)
	}
	return scanRound(q.QueryRowContext(ctx, roundSelect+" AND id=?", key.Local, key.Peer, key.Scope, key.ID), key)
}

func LookupSyncRound(ctx context.Context, key SyncRoundKey) (SyncRound, error) {
	s, err := Current()
	if err != nil {
		return SyncRound{}, err
	}
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return SyncRound{}, err
	}
	defer conn.Close()
	if err := recoverImport(conn, s.dir); err != nil {
		return SyncRound{}, err
	}
	return findRound(ctx, conn, key)
}

// StageSyncRound writes a private, complete plan before making it available
// for commit. A stage filename never comes from the transport.
func StageSyncRound(ctx context.Context, key SyncRoundKey, initiator, expected string, payload []byte, attachmentBytes int64, policies ...SyncRoundPolicy) (SyncRound, error) {
	if _, err := uuid.Parse(key.ID); err != nil || attachmentBytes < 0 || key.Local == key.Peer || key.Local == "" || key.Peer == "" || key.Scope != FullSyncScope ||
		len(key.Manifest) != 64 || expected == "" || initiator != key.Local && initiator != key.Peer {
		return SyncRound{}, ErrSyncRoundConflict
	}
	s, err := Current()
	if err != nil {
		return SyncRound{}, err
	}
	dir := filepath.Join(s.dir, ".sync-pending")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return SyncRound{}, err
	}
	name := key.ID + "-" + uuid.NewString() + ".json"
	path := filepath.Join(dir, name)
	if err := atomicFile(path, payload); err != nil {
		return SyncRound{}, err
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(path)
		}
	}()
	var result SyncRound
	err = transaction(s.db, func(tx *sql.Tx) error {
		old, err := findRound(ctx, tx, key)
		if err == nil {
			if old.Expected != expected || old.Initiator != initiator || old.State == RoundAbandoned {
				return ErrSyncRoundConflict
			}
			result = old
			return nil
		}
		if !errors.Is(err, ErrSyncRoundAbsent) {
			return err
		}
		pair := key
		pair.ID, pair.Manifest = "", ""
		if _, err := findRound(ctx, tx, pair); !errors.Is(err, ErrSyncRoundAbsent) {
			if err != nil {
				return err
			}
			return ErrSyncRoundBusy
		}
		version, _, _, err := readProfileVersion(ctx, s, tx)
		if err != nil {
			return err
		}
		if version.String() != expected {
			return ErrPreviewStale
		}
		var policy SyncRoundPolicy
		if len(policies) > 0 {
			policy = policies[0]
		}
		configs, err := pendingConfigsForRound(ctx, tx, key, policy)
		if err != nil {
			return err
		}
		var acknowledged map[string]SyncCursor
		if len(configs) > 0 || len(policy.Deferred) > 0 {
			base, err := readSyncBaseline(ctx, tx, key.Local, key.Peer, key.Scope, version)
			if err != nil && !errors.Is(err, ErrSyncBaselineUnavailable) {
				return err
			}
			acknowledged = base.Acknowledged
		}
		sources, err := readSyncSources(ctx, tx, version.Sequence, configs, acknowledged, policy.Deferred)
		if err != nil {
			return err
		}
		result = SyncRound{Key: key, Initiator: initiator, Expected: expected, State: RoundPrepared, Stage: name, StageHash: stageDigest(payload), Receipt: SyncRoundReceipt{Before: version, Sources: sources, AttachmentBytes: attachmentBytes}}
		r, err := json.Marshal(result.Receipt)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO sync_manual_rounds
			(local_id,peer_id,scope,generation,id,manifest,initiator,expected,state,stage,stage_hash,receipt)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
			key.Local, key.Peer, key.Scope, key.Generation, key.ID, key.Manifest, initiator, expected, result.State, name, result.StageHash, r); err != nil {
			return err
		}
		return advanceSyncBatch(tx, key.Local, key.Peer, key.Scope, "received", key.ID, key.Manifest, RoundPrepared)
	})
	keep = err == nil && result.Stage == name
	return result, err
}

func ReadSyncStage(r SyncRound) ([]byte, error) {
	s, err := Current()
	if err != nil {
		return nil, err
	}
	if r.Stage == "" || filepath.Base(r.Stage) != r.Stage {
		return nil, ErrSyncRoundAbsent
	}
	b, err := os.ReadFile(filepath.Join(s.dir, ".sync-pending", r.Stage))
	if err != nil {
		return nil, err
	}
	if stageDigest(b) != r.StageHash {
		return nil, ErrSyncRoundConflict
	}
	return b, nil
}

func stageDigest(data []byte) string {
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

func CommitManualRound(ctx context.Context, key SyncRoundKey, files map[string][]byte, apply func(*sql.Tx, string) error) (SyncRound, error) {
	s, err := Current()
	if err != nil {
		return SyncRound{}, err
	}
	r, err := LookupSyncRound(ctx, key)
	if err != nil {
		return SyncRound{}, err
	}
	if r.State == RoundCommitted || r.State == RoundConfirmed {
		return r, nil
	}
	if r.State != RoundPrepared {
		return SyncRound{}, ErrSyncRoundConflict
	}
	err = commitImport(ctx, Snapshot{}, r.Expected, files, func(tx *sql.Tx) error {
		before, err := findRound(ctx, tx, key)
		if err != nil {
			return err
		}
		if before.State != RoundPrepared || before.Stage != r.Stage || before.PeerReceipt.Before.Device == "" {
			return ErrSyncRoundConflict
		}
		if err = apply(tx, before.Receipt.Before.Device); err != nil {
			return err
		}
		after, portable, secret, err := readProfileVersion(ctx, s, tx)
		if err != nil {
			return err
		}
		for path, b := range files {
			if b == nil {
				delete(portable, path)
			} else {
				portable[path] = b
			}
		}
		after.Config = configVersion(portable, secret)
		r.Receipt.After, r.State = after, RoundCommitted
		body, err := json.Marshal(r.Receipt)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE sync_manual_rounds SET state=?,receipt=? WHERE local_id=? AND peer_id=? AND scope=? AND id=?`,
			r.State, body, key.Local, key.Peer, key.Scope, key.ID); err != nil {
			return err
		}
		return advanceSyncBatch(tx, key.Local, key.Peer, key.Scope, "received", key.ID, key.Manifest, RoundCommitted)
	}, false, key.Peer)
	return r, err
}

func (d DeferredRecords) contains(entity, record, route string) bool {
	if len(d) == 0 {
		return false
	}
	switch entity {
	case "chat_messages", "chat_rollbacks":
		// Older log rows lack routing information. Keep them open until recheck.
		return route == "" || d["chat_sessions"][route]
	case "chat_states", "inline_anchors":
		return d["chat_sessions"][record]
	default:
		return d[entity][record]
	}
}

func readSyncSources(ctx context.Context, tx *sql.Tx, upper int64, configs []SyncPendingConfig, acknowledged map[string]SyncCursor, deferred DeferredRecords) (map[string]SyncCursor, error) {
	pending := map[string]bool{}
	for _, item := range configs {
		for id := range item.Local {
			pending[id] = true
		}
	}
	rows, err := tx.QueryContext(ctx, "SELECT device_id,origin_seq,change_id,entity,record_id,route_key FROM change_log WHERE seq<=? ORDER BY device_id,origin_seq", upper)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sources := map[string]SyncCursor{}
	for rows.Next() {
		var source, id, entity, record, route string
		var sequence int64
		if err := rows.Scan(&source, &sequence, &id, &entity, &record, &route); err != nil {
			return nil, err
		}
		cursor := sources[source]
		reason := "observed"
		switch {
		case entity == "settings" && pending[record] && !coversSyncPosition(acknowledged[source], sequence):
			reason = "configuration"
		case deferred.contains(entity, record, route) && !coversSyncPosition(acknowledged[source], sequence):
			reason = "session"
		}
		if reason == "observed" && sequence == cursor.Continuous+1 {
			cursor.Continuous, cursor.Tip = sequence, id
		} else if last := len(cursor.Gaps) - 1; last >= 0 && cursor.Gaps[last].Through+1 == sequence && cursor.Gaps[last].Reason == reason {
			cursor.Gaps[last].Through = sequence
		} else {
			cursor.Gaps = append(cursor.Gaps, SyncGap{From: sequence, Through: sequence, Reason: reason})
		}
		sources[source] = cursor
	}
	return sources, rows.Err()
}

func ConfirmManualRound(ctx context.Context, key SyncRoundKey, peer SyncRoundReceipt, settings map[string]string, policy SyncRoundPolicy) error {
	s, err := Current()
	if err != nil {
		return err
	}
	var stage string
	err = transaction(s.db, func(tx *sql.Tx) error {
		r, err := findRound(ctx, tx, key)
		if err != nil {
			return err
		}
		if r.State == RoundConfirmed {
			saved, _ := json.Marshal(r.PeerReceipt)
			provided, _ := json.Marshal(peer)
			if string(saved) != string(provided) {
				return ErrSyncRoundConflict
			}
			return nil
		}
		if r.State != RoundCommitted || !validSyncReceipt(peer) || r.PeerReceipt.Before != peer.Before {
			return ErrSyncRoundConflict
		}
		savedSources, _ := json.Marshal(r.PeerReceipt.Sources)
		offeredSources, _ := json.Marshal(peer.Sources)
		if string(savedSources) != string(offeredSources) {
			return ErrSyncRoundConflict
		}
		var epoch string
		if err := tx.QueryRowContext(ctx, "SELECT epoch FROM sync_profile WHERE id=1").Scan(&epoch); err != nil {
			return err
		}
		local := r.Receipt
		if epoch != local.After.Epoch {
			return ErrPreviewStale
		}
		configs, err := pendingConfigsForRound(ctx, tx, key, policy)
		if err != nil {
			return err
		}
		retained := map[string]syncConfigurationTag{}
		if len(configs) > 0 {
			previous, err := readSyncConfigurationTags(ctx, tx, key.Local, key.Peer)
			if err != nil {
				return err
			}
			for _, item := range configs {
				for id := range item.Local {
					delete(settings, id)
					if tag, exists := previous[id]; exists {
						retained[id] = tag
					}
				}
			}
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM sync_relationships WHERE local_id=? AND peer_id=?`, key.Local, key.Peer); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO sync_relationships VALUES(?,?,?,?,?,?,?,?,?,?)`,
			key.Local, key.Peer, key.Scope, key.Manifest, local.After.Epoch, peer.After.Epoch,
			local.Before.Sequence, peer.Before.Sequence, local.After.Config, peer.After.Config); err != nil {
			return err
		}
		for direction, sources := range map[string]map[string]SyncCursor{"received": peer.Sources, "acknowledged": local.Sources} {
			for origin, cursor := range sources {
				gaps, err := json.Marshal(cursor.Gaps)
				if err != nil {
					return err
				}
				if _, err = tx.ExecContext(ctx, `INSERT INTO sync_cursors VALUES(?,?,?,?,?,?,?)`,
					key.Local, key.Peer, direction, origin, cursor.Continuous, cursor.Tip, gaps); err != nil {
					return err
				}
			}
		}
		if policy.Pending != nil {
			if err := replaceSyncPendingConfigs(ctx, tx, key, configs); err != nil {
				return err
			}
		}
		if err := setSyncConfiguration(tx, key.Local, key.Peer, key.Manifest, settings, retained); err != nil {
			return err
		}
		body, err := json.Marshal(peer)
		if err != nil {
			return err
		}
		stage = r.Stage
		if _, err = tx.ExecContext(ctx, `UPDATE sync_manual_rounds SET state=?,stage='',peer_receipt=?
			WHERE local_id=? AND peer_id=? AND scope=? AND id=?`, RoundConfirmed, body, key.Local, key.Peer, key.Scope, key.ID); err != nil {
			return err
		}
		if policy.Default != nil {
			if err := confirmSyncDefault(ctx, tx, key, r.Initiator, *policy.Default); err != nil {
				return err
			}
		}
		return advanceSyncBatch(tx, key.Local, key.Peer, key.Scope, "received", key.ID, key.Manifest, "acknowledged")
	})
	if err == nil && stage != "" {
		_ = os.Remove(filepath.Join(s.dir, ".sync-pending", stage))
	}
	return err
}

func validSyncReceipt(r SyncRoundReceipt) bool {
	if r.Before.Device == "" || r.Before.Device != r.After.Device || r.Before.Epoch != r.After.Epoch ||
		len(r.Sources) > maxPlannedChanges || r.AttachmentBytes < 0 || r.Before.Sequence < 0 || r.Before.Sequence > r.After.Sequence || r.After.Epoch == "" || r.Before.Config == "" || r.After.Config == "" {
		return false
	}
	for origin, cursor := range r.Sources {
		if !validSyncCursor(origin, cursor) || cursor.Continuous > r.Before.Sequence || len(cursor.Gaps) > maxPlannedChanges {
			return false
		}
	}
	return true
}

// RecordSyncPeerReady binds the opposing prepared proof before either local
// direction can be committed. It cannot overwrite another source watermark.
func RecordSyncPeerReady(ctx context.Context, key SyncRoundKey, proof SyncRoundReceipt) error {
	if !validSyncReceipt(SyncRoundReceipt{Before: proof.Before, After: proof.Before, Sources: proof.Sources}) {
		return ErrSyncRoundConflict
	}
	proof.After = Version{}
	proof.AttachmentBytes = 0
	body, err := json.Marshal(proof)
	if err != nil {
		return err
	}
	return run(func(_ *Store, tx *sql.Tx) error {
		r, err := findRound(ctx, tx, key)
		if err != nil {
			return err
		}
		if r.State == RoundAbandoned {
			return ErrSyncRoundConflict
		}
		if r.PeerReceipt.Before.Device != "" {
			r.PeerReceipt.After = Version{}
			r.PeerReceipt.AttachmentBytes = 0
			saved, _ := json.Marshal(r.PeerReceipt)
			if string(saved) != string(body) {
				return ErrSyncRoundConflict
			}
			return nil
		}
		_, err = tx.ExecContext(ctx, `UPDATE sync_manual_rounds SET peer_receipt=?
			WHERE local_id=? AND peer_id=? AND scope=? AND id=?`, body, key.Local, key.Peer, key.Scope, key.ID)
		return err
	})
}

// RetireSyncRound preserves committed facts while allowing a new comparison.
// It does not acknowledge any source position of a superseded batch.
func RetireSyncRound(ctx context.Context, key SyncRoundKey) (SyncRound, error) {
	s, err := Current()
	if err != nil {
		return SyncRound{}, err
	}
	var result SyncRound
	var stage string
	err = transaction(s.db, func(tx *sql.Tx) error {
		r, err := findRound(ctx, tx, key)
		if err != nil {
			return err
		}
		result = r
		if r.State == RoundAbandoned {
			return nil
		}
		if r.State == RoundConfirmed {
			return ErrSyncRoundConflict
		}
		stage = r.Stage
		result.State, result.Stage = RoundAbandoned, ""
		_, err = tx.ExecContext(ctx, `UPDATE sync_manual_rounds SET state=?,stage=''
			WHERE local_id=? AND peer_id=? AND scope=? AND id=?`, result.State, key.Local, key.Peer, key.Scope, key.ID)
		return err
	})
	if err == nil && stage != "" {
		_ = os.Remove(filepath.Join(s.dir, ".sync-pending", stage))
	}
	return result, err
}

// VerifySyncOrigins checks peer-supplied identities against local history
// before a plan can use them. Forwarded operations may introduce new sources,
// but cannot introduce a previously unknown operation from this device.
func VerifySyncOrigins(ctx context.Context, expected string, changes []Change) error {
	s, err := Current()
	if err != nil {
		return err
	}
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	version, _, _, err := readProfileVersion(ctx, s, conn)
	if err != nil {
		return err
	}
	if version.String() != expected {
		return ErrPreviewStale
	}
	stmt, err := conn.PrepareContext(ctx, `SELECT change_id,device_id,origin_seq,entity,record_id,operation,changed_ms
		FROM change_log WHERE change_id=? OR (device_id=? AND origin_seq=?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, c := range changes {
		if c.ID == "" {
			continue
		}
		rows, err := stmt.QueryContext(ctx, c.ID, c.Device, c.OriginSeq)
		if err != nil {
			return err
		}
		found := false
		for rows.Next() {
			var known Change
			err = rows.Scan(&known.ID, &known.Device, &known.OriginSeq, &known.Entity, &known.Record, &known.Operation, &known.ChangedMS)
			if err != nil || found || known != c {
				_ = rows.Close()
				return ErrSyncRoundConflict
			}
			found = true
		}
		err = rows.Err()
		_ = rows.Close()
		if err != nil {
			return err
		}
		if !found && c.Device == version.Device {
			return ErrSyncRoundConflict
		}
	}
	return nil
}

func SyncDataDirectory() (string, error) {
	s, err := Current()
	if err != nil {
		return "", err
	}
	return s.dir, nil
}

// removeUnreferencedSyncStages runs before a profile accepts new transfers.
func removeUnreferencedSyncStages(db *sql.DB, dir string) error {
	dir = filepath.Join(dir, ".sync-pending")
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	rows, err := db.Query("SELECT stage FROM sync_manual_rounds WHERE stage<>''")
	if err != nil {
		return err
	}
	defer rows.Close()
	used := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		used[name] = true
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() && !used[entry.Name()] {
			_ = os.Remove(filepath.Join(dir, entry.Name()))
		}
	}
	return nil
}

// ReadSyncIgnored returns local inline-history decisions only for the compared
// sessions. Decisions are private and are excluded from portable snapshots.
func ReadSyncIgnored(ctx context.Context, expected string, sessions map[string]bool) (map[string][2]string, error) {
	result := map[string][2]string{}
	if len(sessions) == 0 {
		return result, nil
	}
	store, err := Current()
	if err != nil {
		return nil, err
	}
	conn, err := store.db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	version, _, _, err := readProfileVersion(ctx, store, conn)
	if err != nil {
		return nil, err
	}
	if version.String() != expected {
		return nil, ErrPreviewStale
	}
	rows, err := conn.QueryContext(ctx, "SELECT session_key,local_hash,other_hash FROM ignored_histories")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var pair [2]string
		if err := rows.Scan(&key, &pair[0], &pair[1]); err != nil {
			return nil, err
		}
		if sessions[key] {
			result[key] = pair
		}
	}
	return result, rows.Err()
}

// NewSyncChoiceVersions reserves the next positions in the proposed plan, not
// in the live log. The commit's version check detects intervening local edits.
func NewSyncChoiceVersions(ctx context.Context, expected string, records []string) (map[string]Change, error) {
	result := make(map[string]Change, len(records))
	if len(records) == 0 {
		return result, nil
	}
	s, err := Current()
	if err != nil {
		return nil, err
	}
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	version, _, _, err := readProfileVersion(ctx, s, conn)
	if err != nil {
		return nil, err
	}
	if version.String() != expected {
		return nil, ErrPreviewStale
	}
	var next int64
	if err := conn.QueryRowContext(ctx, "SELECT coalesce(max(origin_seq),0) FROM change_log WHERE device_id=?", version.Device).Scan(&next); err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	for _, record := range records {
		next++
		result[record] = Change{ID: uuid.NewString(), Device: version.Device, Entity: "settings",
			Record: record, Operation: "update", OriginSeq: next, ChangedMS: now}
	}
	return result, nil
}
