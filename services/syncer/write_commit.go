package syncer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"

	"hreader/services/database"
	"hreader/services/exchange"
	"hreader/services/network"
)

// WriteResult describes the two durable directions of one user-authorized round.
type WriteResult struct {
	ID, Local, Peer     string
	AttachmentBytes     int64
	PeerAttachmentBytes int64
	Pending             int  `json:",omitempty"`
	PendingUnknown      bool `json:",omitempty"`
	Changed             bool `json:"-"`
}

type roundCommand struct {
	Ref     writeRef
	Receipt database.SyncRoundReceipt
}

type roundStatus struct {
	Ref       writeRef
	State     string
	Initiator string
	Receipt   database.SyncRoundReceipt
}

// diskWrite is a private staging file in the profile. It can contain the
// proposed providers JSON and must never be returned in an RPC response.
type diskWrite struct {
	Offer                   writeOffer
	Pending                 *[]database.SyncPendingConfig
	SharedChoices           bool
	Files                   map[string][]byte
	Providers               []byte
	Added, Updated, Deleted []exchange.Key
	Derived                 []exchange.Key
	Records                 []record
	Chats                   map[string]exchange.History
	Branches                []branch
	Ignored                 map[string][2]string
	Sessions                []string
	Assets                  map[string]int64
	OutgoingAssets          map[string]int64
	AttachmentBytes         int64
}

func stagePlan(p preparedWrite, m writeMaterial, current map[string][]byte) diskWrite {
	plan := m.Plan
	providers, changed := m.Files[providersFile]
	if !changed {
		providers = current[providersFile]
	}
	out := diskWrite{
		Offer: p.offer, Pending: p.pendingConfigs, SharedChoices: p.sharedChoices, Files: m.Files, Providers: providers, Assets: m.Assets, OutgoingAssets: p.outgoingAssets, AttachmentBytes: m.Bytes,
		Added: plan.Added, Updated: plan.Updated, Deleted: plan.Deleted, Chats: plan.Result.Chats, Ignored: plan.Result.Ignored,
		Derived: slices.Collect(maps.Keys(plan.Derived)),
	}
	sessionScope := map[string]bool{}
	for k, r := range plan.Result.Records {
		out.Records = append(out.Records, record{k, r})
		if k.Entity == "chat_sessions" {
			sessionScope[k.ID] = true
		}
	}
	for f, target := range plan.Result.Branches {
		out.Branches = append(out.Branches, branch{f, target})
	}
	out.Sessions = slices.Sorted(maps.Keys(sessionScope))
	return out
}

func (d diskWrite) plan() exchange.Plan {
	p := exchange.Plan{Result: exchange.NewState(), Derived: map[exchange.Key]bool{}, Added: d.Added, Updated: d.Updated, Deleted: d.Deleted}
	p.Result.Chats, p.Result.Ignored = d.Chats, d.Ignored
	for _, key := range d.Derived {
		p.Derived[key] = true
	}
	for _, r := range d.Records {
		p.Result.Records[r.Key] = r.Value
	}
	for _, b := range d.Branches {
		p.Result.Branches[b.Fork] = b.Target
	}
	return p
}

func roundKey(ch *network.Channel, ref writeRef) database.SyncRoundKey {
	local, peer := ch.PeerIdentities()
	return database.SyncRoundKey{Local: local, Peer: peer, Scope: database.FullSyncScope, Generation: ch.PairingGeneration(), ID: ref.ID, Manifest: ref.Manifest}
}

func readableRound(r database.SyncRound) roundStatus {
	return roundStatus{writeRef{r.Key.ID, r.Key.Manifest}, r.State, r.Initiator, r.Receipt}
}

func stageLocal(ctx context.Context, p preparedWrite) (database.SyncRound, error) {
	key := roundKey(p.channel, p.ref())
	prior, err := database.LookupSyncRound(ctx, key)
	if err == nil || !errors.Is(err, database.ErrSyncRoundAbsent) {
		return prior, err
	}
	material, err := collectWriteMaterial(ctx, p)
	if err != nil {
		return database.SyncRound{}, err
	}
	_, files, err := database.ReadSyncFiles(ctx, p.expectedVersion())
	if err != nil {
		return database.SyncRound{}, err
	}
	body, err := json.Marshal(stagePlan(p, material, files))
	if err != nil {
		return database.SyncRound{}, err
	}
	var result database.SyncRound
	err = p.channel.WithWriteAuthorization(func() error {
		var err error
		if p.offer.Automatic != "" {
			if err := requireDefaultSyncPermission(ctx, p.channel, p.offer.Automatic); err != nil {
				return err
			}
		}
		result, err = database.StageSyncRound(ctx, key, p.offer.Initiator, p.expectedVersion(), body, material.Bytes, database.SyncRoundPolicy{Pending: p.pendingConfigs, Deferred: p.deferred})
		return err
	})
	return result, err
}

func readDiskWrite(r database.SyncRound) (diskWrite, error) {
	b, err := database.ReadSyncStage(r)
	if err != nil {
		return diskWrite{}, errors.New("本机同步暂存不可用")
	}
	var d diskWrite
	if json.Unmarshal(b, &d) != nil || d.Offer.Protocol != writeProtocol || d.Offer.ID != r.Key.ID ||
		d.Offer.Scope != r.Key.Scope || d.Offer.Generation != r.Key.Generation || d.Offer.Initiator != r.Initiator {
		return diskWrite{}, errors.New("本机同步暂存校验失败")
	}
	return d, nil
}

func (s *Service) commitLocal(ctx context.Context, ch *network.Channel, r database.SyncRound, peer database.SyncRoundReceipt, reserved bool) (database.SyncRound, error) {
	if r.State == database.RoundCommitted || r.State == database.RoundConfirmed {
		return r, nil
	}
	d, err := readDiskWrite(r)
	if err != nil {
		return r, err
	}
	// A shared choice uses the initiator's next local origin position.
	// Never publish it on the responder before the owner has committed it.
	if d.SharedChoices && r.Initiator != r.Key.Local && (peer.Before.String() != d.Offer.SourceVersion ||
		peer.After.Device != peer.Before.Device || peer.After.Epoch != peer.Before.Epoch || peer.After.Sequence <= peer.Before.Sequence || peer.After.Config == "") {
		return r, database.ErrSyncRoundConflict
	}
	dir, _, err := database.ReadSyncFiles(ctx, r.Expected)
	if err != nil {
		return r, err
	}
	for hash, size := range d.Assets {
		if !checkWriteAsset(dir, hash, size) {
			if err := fetchAsset(ctx, ch, readableRound(r).Ref, dir, hash, size); err != nil {
				return r, err
			}
		}
	}
	if !reserved {
		if d.Offer.Automatic != "" && peer.After.Device == "" && d.overlapsAnswer() {
			return r, database.ErrSyncSessionActive
		}
		release, err := database.ReserveSyncSessions(d.changedSessions())
		if err != nil {
			return r, err
		}
		defer release()
	}
	plan := d.plan()
	err = ch.WithWriteAuthorization(func() error {
		if d.Offer.Automatic != "" && peer.After.Device != "" &&
			(peer.After.Device != peer.Before.Device || peer.After.Epoch != peer.Before.Epoch ||
				peer.After.Sequence < peer.Before.Sequence || peer.After.Config == "") {
			return database.ErrSyncRoundConflict
		}
		if d.Offer.Automatic != "" && peer.After.Device == "" {
			if err := requireDefaultSyncPermission(ctx, ch, d.Offer.Automatic); err != nil {
				return err
			}
		}
		var err error
		r, err = database.CommitManualRound(ctx, r.Key, d.Files, func(tx *sql.Tx, device string) error {
			if len(plan.Added)+len(plan.Updated)+len(plan.Deleted)+len(plan.Result.Branches)+len(plan.Result.Ignored) == 0 {
				return nil
			}
			return exchange.WriteScopedPlan(tx, device, plan, d.Assets, d.Sessions)
		})
		return err
	})
	if err == nil && s.onWrite != nil {
		keys := slices.Concat(d.Added, d.Updated, d.Deleted)
		if len(keys) > 0 {
			s.onWrite(WriteNotice{ID: r.Key.ID, Records: keys})
		}
	}
	return r, err
}

type WriteNotice struct {
	ID             string
	Records        []exchange.Key
	DisplayVersion uint64
}

// OnWrite registers the desktop notification before starting the manager.
func (s *Service) OnWrite(fn func(WriteNotice)) { s.onWrite = fn }

// An answer can start after the version check. Replan only before either
// side commits. Once a receipt exists, recovery must keep the original plan.
func (d diskWrite) overlapsAnswer() bool {
	for _, id := range database.AnsweringSessions() {
		if slices.Contains(d.Sessions, id) {
			return true
		}
	}
	return false
}

func (d diskWrite) changedSessions() []string {
	var sessions []string
	for _, k := range slices.Concat(d.Added, d.Updated, d.Deleted) {
		if k.Entity == "chat_sessions" {
			sessions = append(sessions, k.ID)
		}
	}
	return sessions
}

func (s *Service) PendingWrite(ctx context.Context, ch *network.Channel) (WriteResult, error) {
	if !ch.SyncAllowed() || ch.WriteVersion() == 0 {
		return WriteResult{}, nil
	}
	r, err := database.LookupSyncRound(ctx, roundKey(ch, writeRef{}))
	if errors.Is(err, database.ErrSyncRoundAbsent) {
		return WriteResult{}, nil
	}
	return WriteResult{ID: r.Key.ID, Local: r.State}, safeWriteError(err)
}

func rememberPeerReady(ctx context.Context, ch *network.Channel, local database.SyncRound, peer database.SyncRoundReceipt) error {
	if local.PeerReceipt.Before.Device == "" {
		d, err := readDiskWrite(local)
		if err != nil {
			return err
		}
		expected := d.Offer.SourceVersion
		if d.Offer.Initiator == local.Key.Local {
			expected = d.Offer.TargetVersion
		}
		if peer.Before.String() != expected {
			return database.ErrSyncRoundConflict
		}
	}
	return ch.WithWriteAuthorization(func() error {
		return database.RecordSyncPeerReady(ctx, local.Key, peer)
	})
}

func retireRound(ctx context.Context, ch *network.Channel, r database.SyncRound) (database.SyncRound, error) {
	err := ch.WithWriteAuthorization(func() error {
		var err error
		r, err = database.RetireSyncRound(ctx, r.Key)
		return err
	})
	return r, err
}

func needsFreshPreview(ctx context.Context, ch *network.Channel, r database.SyncRound, ref writeRef) error {
	if _, err := callWriteRound(ctx, ch, "write.recompare", roundCommand{Ref: ref}); err != nil {
		return err
	}
	_, err := retireRound(ctx, ch, r)
	if err != nil {
		return err
	}
	return database.ErrPreviewStale
}

func (s *Service) confirmLocal(ctx context.Context, ch *network.Channel, r database.SyncRound, peer database.SyncRoundReceipt) error {
	var settings map[string]string
	var policy database.SyncRoundPolicy
	var automatic bool
	if r.State != database.RoundConfirmed {
		d, err := readDiskWrite(r)
		if err != nil {
			return err
		}
		expected := d.Offer.SourceVersion
		if d.Offer.Initiator == r.Key.Local {
			expected = d.Offer.TargetVersion
		}
		if peer.Before.String() != expected {
			return database.ErrSyncRoundConflict
		}
		if defaultSyncCapable(ch) {
			policy.Default = d.Offer.DefaultSync
		}
		policy.Pending = d.Pending
		automatic = d.Offer.Automatic != ""
		settings, err = configurationValues(d.Providers)
		if err == nil && ch.WriteVersion() >= network.ModelPreferencesWriteVersion {
			settings[database.ModelPreferencesTag] = "1"
		}
		if err != nil {
			return errWriteCredential
		}
	}
	var beforeCount int
	var beforeErr error
	if automatic && s.automatic != nil {
		beforeCount, beforeErr = database.ReadSyncPendingCount(ctx, r.Key)
	}
	err := ch.WithWriteAuthorization(func() error {
		return database.ConfirmManualRound(ctx, r.Key, peer, settings, policy)
	})
	if err == nil && s.automatic != nil {
		if policy.Default != nil {
			s.automatic.setting(ch, true)
		}
		if automatic {
			result := WriteResult{Local: database.RoundConfirmed, Peer: database.RoundConfirmed, Changed: receiptChanged(r.Receipt) || receiptChanged(peer)}
			result.readPending(ctx, ch)
			s.automatic.completed(ch, result, beforeCount, beforeErr == nil)
		}
	}
	return err
}

func (s *Service) handleRound(ctx context.Context, ch *network.Channel, method string, req roundCommand) (roundStatus, error) {
	if ch == nil || ch.WriteVersion() == 0 {
		return roundStatus{}, network.ErrSyncWriteUnavailable
	}
	if !ch.RemoteComparisonReserved() || req.Ref.ID == "" || req.Ref.Manifest == "" {
		return roundStatus{}, errInvalidConfirmation
	}
	key := roundKey(ch, req.Ref)
	r, err := database.LookupSyncRound(ctx, key)
	if method == "write.stage" && errors.Is(err, database.ErrSyncRoundAbsent) {
		p, err := s.findPrepared(ch, req.Ref)
		if err != nil {
			return roundStatus{}, err
		}
		if !p.reverse {
			return roundStatus{}, errInvalidConfirmation
		}
		r, err := stageLocal(ctx, p)
		if err == nil {
			err = rememberPeerReady(ctx, ch, r, req.Receipt)
		}
		return readableRound(r), err
	}
	if err != nil {
		return roundStatus{}, err
	}
	switch method {
	case "write.stage":
		err = rememberPeerReady(ctx, ch, r, req.Receipt)
	case "write.status":
	case "write.recompare":
		r, err = retireRound(ctx, ch, r)
		if err == nil {
			s.forgetPrepared(req.Ref)
		}
	case "write.ready":
		if r.State == database.RoundPrepared {
			err = requireWriteVersion(ctx, r.Expected)
		}
	case "write.commit":
		if err = rememberPeerReady(ctx, ch, r, req.Receipt); err == nil {
			r, err = s.commitLocal(ctx, ch, r, req.Receipt, false)
		}
	case "write.confirm":
		err = s.confirmLocal(ctx, ch, r, req.Receipt)
		if err == nil {
			r.State = database.RoundConfirmed
			s.forgetPrepared(req.Ref)
		}
	default:
		err = errInvalidConfirmation
	}
	return readableRound(r), err
}

func callWriteRound(ctx context.Context, ch *network.Channel, method string, request roundCommand) (roundStatus, error) {
	return callCheckedRound(ctx, ch, method, request, nil)
}

func callCheckedRound(ctx context.Context, ch *network.Channel, method string, request roundCommand, check func() error) (roundStatus, error) {
	var remote roundStatus
	if err := ch.CallChecked(ctx, method, request, &remote, check); err != nil {
		return roundStatus{}, err
	}
	if remote.Ref != request.Ref || remote.State != database.RoundPrepared && remote.State != database.RoundCommitted && remote.State != database.RoundConfirmed && remote.State != database.RoundAbandoned {
		return roundStatus{}, database.ErrSyncRoundConflict
	}
	return remote, nil
}

// ConfirmWrite authorizes only the preview referenced by confirmation.
func (s *Service) ConfirmWrite(ctx context.Context, ch *network.Channel, confirmation string, choices map[string]exchange.Choice, enableDefault ...bool) (WriteResult, error) {
	return s.confirmWrite(ctx, ch, confirmation, choices, len(enableDefault) > 0 && enableDefault[0], "")
}

func (s *Service) confirmWrite(ctx context.Context, ch *network.Channel, confirmation string, choices map[string]exchange.Choice, enableDefault bool, permission string) (result WriteResult, resultErr error) {
	defer func() { resultErr = safeWriteError(resultErr) }()
	if !ch.SyncAllowed() || ch.WriteVersion() == 0 {
		return WriteResult{}, network.ErrSyncWriteUnavailable
	}
	ctx, stop := context.WithTimeout(ctx, 5*time.Minute)
	defer stop()
	release, err := ch.BeginComparison(ctx)
	if err != nil {
		return WriteResult{}, err
	}
	defer release()
	if _, err := database.LookupSyncRound(ctx, roundKey(ch, writeRef{})); !errors.Is(err, database.ErrSyncRoundAbsent) {
		if err != nil {
			return WriteResult{}, err
		}
		return WriteResult{}, database.ErrSyncRoundBusy
	}
	p, err := s.prepareWrite(ctx, ch, confirmation, choices, enableDefault, permission)
	if err != nil {
		return WriteResult{}, err
	}
	// Once staged, the durable record owns recovery, including asset requests.
	defer s.forgetPrepared(p.ref())
	local, err := stageLocal(ctx, p)
	if err != nil {
		return WriteResult{}, err
	}
	request := roundCommand{Ref: p.ref(), Receipt: local.Receipt}
	peer, err := callWriteRound(ctx, ch, "write.stage", request)
	if err != nil {
		return WriteResult{ID: p.offer.ID, Local: local.State}, err
	}
	s.CancelWritePreview(ch, confirmation)
	return s.finishWriteRound(ctx, ch, local, peer)
}

// ResumeWrite continues a previously authorized round without comparing or
// committing other changes.
func (s *Service) ResumeWrite(ctx context.Context, ch *network.Channel) (result WriteResult, resultErr error) {
	defer func() { resultErr = safeWriteError(resultErr) }()
	if !ch.SyncAllowed() || ch.WriteVersion() == 0 {
		return WriteResult{}, network.ErrSyncWriteUnavailable
	}
	ctx, stop := context.WithTimeout(ctx, 5*time.Minute)
	defer stop()
	release, err := ch.BeginComparison(ctx)
	if err != nil {
		return WriteResult{}, err
	}
	defer release()
	local, err := database.LookupSyncRound(ctx, roundKey(ch, writeRef{}))
	if err != nil {
		return WriteResult{}, err
	}
	peer, err := callWriteRound(ctx, ch, "write.status", roundCommand{Ref: readableRound(local).Ref})
	if err != nil {
		if local.State == database.RoundPrepared && err.Error() == database.ErrSyncRoundAbsent.Error() {
			_, err = retireRound(ctx, ch, local)
			if err == nil {
				err = database.ErrPreviewStale
			}
		}
		return WriteResult{ID: local.Key.ID, Local: local.State}, err
	}
	result, err = s.finishWriteRound(ctx, ch, local, peer)
	if err == nil || errors.Is(err, database.ErrPreviewStale) {
		s.forgetPrepared(readableRound(local).Ref)
	}
	return result, err
}

func (s *Service) finishWriteRound(ctx context.Context, ch *network.Channel, local database.SyncRound, peer roundStatus) (WriteResult, error) {
	result := WriteResult{
		ID: local.Key.ID, Local: local.State, Peer: peer.State,
		AttachmentBytes: local.Receipt.AttachmentBytes, PeerAttachmentBytes: peer.Receipt.AttachmentBytes,
	}
	if peer.Initiator != local.Initiator {
		return result, database.ErrSyncRoundConflict
	}
	if peer.State == database.RoundAbandoned {
		_, err := retireRound(ctx, ch, local)
		if err == nil {
			err = database.ErrPreviewStale
		}
		return result, err
	}
	if local.State == database.RoundCommitted || peer.State == database.RoundCommitted || peer.State == database.RoundConfirmed {
		if err := markAutomaticCommit(ctx); err != nil {
			return result, err
		}
	}
	if err := rememberPeerReady(ctx, ch, local, peer.Receipt); err != nil {
		return result, err
	}
	originFirst := false
	var authorizeFirstCommit func() error
	if local.State == database.RoundPrepared {
		d, err := readDiskWrite(local)
		if err != nil {
			return result, err
		}
		firstAutomatic := d.Offer.Automatic != "" && peer.State == database.RoundPrepared
		if firstAutomatic && d.overlapsAnswer() {
			return result, needsFreshPreview(ctx, ch, local, peer.Ref)
		}
		release, err := database.ReserveSyncSessions(d.changedSessions())
		if err != nil {
			if firstAutomatic && errors.Is(err, database.ErrSyncSessionActive) {
				return result, needsFreshPreview(ctx, ch, local, peer.Ref)
			}
			return result, err
		}
		defer release()
		result.AttachmentBytes = d.AttachmentBytes
		originFirst = d.SharedChoices && local.Initiator == local.Key.Local
		if firstAutomatic {
			permission, err := defaultSyncPermission(ctx, ch)
			if err != nil || permission != d.Offer.Automatic {
				return result, needsFreshPreview(ctx, ch, local, peer.Ref)
			}
			// A close can win while write.ready or another RPC is in flight.
			// Order the first commit decision against close under the pairing
			// lock, after acquiring the outbound slot. Never hold it over I/O.
			// Once either side has committed, recovery must finish that round.
			authorizeFirstCommit = func() error {
				if d.overlapsAnswer() {
					return database.ErrSyncSessionActive
				}
				return ch.WithWriteAuthorization(func() error {
					if err := requireDefaultSyncPermission(ctx, ch, d.Offer.Automatic); err != nil {
						return err
					}
					return markAutomaticCommit(ctx)
				})
			}
		}
		if err := requireWriteVersion(ctx, local.Expected); err != nil {
			if errors.Is(err, database.ErrPreviewStale) {
				err = needsFreshPreview(ctx, ch, local, peer.Ref)
			}
			return result, err
		}
	}
	request := roundCommand{Ref: peer.Ref, Receipt: local.Receipt}
	if peer.State == database.RoundPrepared {
		if _, err := callWriteRound(ctx, ch, "write.ready", request); err != nil {
			if err.Error() == database.ErrPreviewStale.Error() {
				err = needsFreshPreview(ctx, ch, local, peer.Ref)
			}
			return result, err
		}
	}
	// The caller of ResumeWrite may be either device. Follow the persisted
	// initiator, not the connection direction. Ordinary rounds stay peer-first.
	commitHere := func() error {
		next, err := s.commitLocal(ctx, ch, local, peer.Receipt, true)
		if errors.Is(err, database.ErrPreviewStale) {
			return needsFreshPreview(ctx, ch, local, peer.Ref)
		}
		if err == nil {
			local, result.Local = next, next.State
		}
		return err
	}
	if originFirst {
		if err := commitHere(); err != nil {
			return result, err
		}
		request.Receipt = local.Receipt
	}
	if peer.State == database.RoundPrepared {
		next, err := callCheckedRound(ctx, ch, "write.commit", request, authorizeFirstCommit)
		if err != nil {
			result.Peer = ""
			if local.State == database.RoundPrepared && (err.Error() == errDefaultSyncUnavailable.Error() || authorizeFirstCommit != nil && err.Error() == database.ErrSyncSessionActive.Error()) {
				err = needsFreshPreview(ctx, ch, local, peer.Ref)
			}
			return result, err
		}
		peer, result.Peer = next, next.State
	}
	if local.State == database.RoundPrepared {
		if err := commitHere(); err != nil {
			return result, err
		}
	}
	if peer.State != database.RoundConfirmed {
		request.Receipt = local.Receipt
		next, err := callWriteRound(ctx, ch, "write.confirm", request)
		if err != nil {
			return result, err
		}
		peer, result.Peer = next, next.State
	}
	if err := s.confirmLocal(ctx, ch, local, peer.Receipt); err != nil {
		return result, err
	}
	result.Local = database.RoundConfirmed
	result.Changed = receiptChanged(local.Receipt) || receiptChanged(peer.Receipt)
	result.readPending(ctx, ch)
	return result, nil
}

func receiptChanged(receipt database.SyncRoundReceipt) bool {
	return receipt.Before.Sequence != receipt.After.Sequence || receipt.Before.Config != receipt.After.Config
}

func safeWriteError(err error) error {
	if err == nil {
		return nil
	}
	for _, allowed := range []error{
		context.Canceled, context.DeadlineExceeded, errDefaultSyncUnavailable, database.ErrPreviewStale, database.ErrSyncRoundAbsent,
		database.ErrSyncRoundConflict, database.ErrSyncRoundBusy, network.ErrSyncWriteUnavailable,
		errInvalidConfirmation, errInvalidWriteRecords, errWriteCredential, errWriteAsset, database.ErrSyncSessionActive,
	} {
		if errors.Is(err, allowed) || err.Error() == allowed.Error() {
			return allowed
		}
	}
	return errors.New("本轮同步未完成，请核对两台设备或重试")
}
