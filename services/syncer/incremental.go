package syncer

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"hreader/services/database"
	"hreader/services/exchange"
	"hreader/services/network"
)

const (
	noSyncBaseline     = "没有有效的双方确认基线"
	mismatchedBaseline = "双方确认基线不一致"
	noAssetLookup      = "对方版本不支持跨书附件核对"
	unmappedChange     = "存在无法定位依赖范围的变更"
)

type baselineOffer struct {
	AssetLookup            bool `json:",omitempty"`
	Common                 string
	Version                database.Version
	PeerEpoch              string
	PeerSequence           int64
	Received, Acknowledged string
}

type incrementalReply struct {
	Offer    baselineOffer
	Groups   []string
	Pending  int64
	Fallback string
	Stale    bool
}

type incrementalPlan struct {
	local, remote database.Version
	groups        []string
	pending       int64
	common        string
	full          bool
}

func cursorProof(cursors map[string]database.SyncCursor) string {
	if len(cursors) == 0 {
		return digest([]byte("{}"))
	}
	payload, _ := json.Marshal(cursors)
	return digest(payload)
}

func offer(version database.Version, b database.SyncBaseline) baselineOffer {
	return baselineOffer{
		AssetLookup: true, Common: b.Common, Version: version, PeerEpoch: b.PeerEpoch, PeerSequence: b.PeerSeq,
		Received: cursorProof(b.Received), Acknowledged: cursorProof(b.Acknowledged),
	}
}

func offersMatch(a, b baselineOffer) bool {
	return a.Common != "" && a.Common == b.Common && a.PeerEpoch != "" && b.PeerEpoch != "" &&
		a.PeerEpoch == b.Version.Epoch && b.PeerEpoch == a.Version.Epoch &&
		a.PeerSequence <= b.Version.Sequence && b.PeerSequence <= a.Version.Sequence &&
		a.Received == b.Acknowledged && a.Acknowledged == b.Received
}

func planGroups(changes []database.PlannedChange, configChanged bool) ([]string, bool) {
	names := map[string]bool{}
	if configChanged {
		names["settings"] = true
	}
	for _, c := range changes {
		key := exchange.Key{Entity: c.Entity, ID: c.Record}
		switch key.Entity {
		case "books", "reading_progress", "notes", "highlights", "annotations", "chat_sessions", "settings":
		case "chat_messages", "chat_rollbacks", "chat_states", "inline_anchors":
			key.Entity = "chat_sessions"
			if c.Entity == "chat_messages" || c.Entity == "chat_rollbacks" {
				key.ID = c.Session
			}
			if key.ID == "" {
				return nil, false
			}
		default:
			return nil, false
		}
		names[groupName(key)] = true
	}
	return slices.Sorted(maps.Keys(names)), true
}

func selectIncremental(ctx context.Context, local, peer string, version database.Version) (incrementalReply, error) {
	selected, err := database.SelectSyncChanges(ctx, local, peer, database.FullSyncScope, version)
	switch {
	case errors.Is(err, database.ErrSyncBaselineUnavailable):
		return incrementalReply{Fallback: noSyncBaseline}, nil
	case errors.Is(err, database.ErrSyncOriginGap), errors.Is(err, database.ErrSyncPlanLarge):
		base, baseErr := database.ReadSyncBaseline(ctx, local, peer, database.FullSyncScope, version)
		if baseErr != nil {
			if errors.Is(baseErr, database.ErrSyncBaselineUnavailable) {
				return incrementalReply{Fallback: noSyncBaseline}, nil
			}
			return incrementalReply{}, baseErr
		}
		return incrementalReply{Offer: offer(version, base), Fallback: err.Error()}, nil
	case errors.Is(err, database.ErrPreviewStale):
		return incrementalReply{Stale: true}, nil
	case err != nil:
		return incrementalReply{}, err
	}
	backfill := selected.NeedsModelPreferences && ctx.Value(legacySettingsKey{}) == nil
	names, known := planGroups(selected.Changes, backfill || version.Config != selected.Baseline.LocalConfig)
	// The previous receipt carries the deferred book across restarts, even
	// when every log entry in that batch has already been scanned.
	if book := selected.Baseline.DeferredReading; book != "" && book != version.Reading && !slices.Contains(names, "book:"+book) {
		names = append(names, "book:"+book)
		slices.Sort(names)
	}
	if !known {
		return incrementalReply{Offer: offer(version, selected.Baseline), Fallback: unmappedChange, Pending: selected.Pending}, nil
	}
	return incrementalReply{
		Offer: offer(version, selected.Baseline), Groups: names, Pending: selected.Pending,
	}, nil
}

func (s *Service) serveIncremental(ctx context.Context, raw json.RawMessage) (incrementalReply, error) {
	pair := network.PeerFromContext(ctx)
	var request baselineOffer
	if err := json.Unmarshal(raw, &request); err != nil {
		return incrementalReply{}, err
	}
	version, err := database.CurrentVersion(ctx)
	if err != nil {
		return incrementalReply{}, err
	}
	reply, err := selectIncremental(ctx, pair.Local, pair.Peer, version)
	if err != nil || reply.Stale || reply.Offer.Common == "" {
		return reply, err
	}
	if !offersMatch(request, reply.Offer) {
		return incrementalReply{Fallback: mismatchedBaseline}, nil
	}
	// Older V3 initiators cannot check the complete receiving index.
	if !request.AssetLookup && reply.Fallback == "" {
		reply.Fallback = noAssetLookup
	}
	return reply, nil
}

func (s *Service) incremental(ctx context.Context, ch *network.Channel) (*incrementalPlan, string, error) {
	version, err := database.CurrentVersion(ctx)
	if err != nil {
		return nil, "", err
	}
	local, peer := ch.PeerIdentities()
	a, err := selectIncremental(ctx, local, peer, version)
	if err != nil || a.Offer.Common == "" && a.Fallback != "" {
		return nil, a.Fallback, err
	}
	if a.Stale {
		return nil, "", errPagedStale
	}
	var b incrementalReply
	if err := ch.Call(ctx, "preview.incremental", a.Offer, &b); err != nil {
		return nil, "", err
	}
	if b.Stale {
		return nil, "", errPagedStale
	}
	if b.Offer.Common == "" && b.Fallback != "" {
		return nil, b.Fallback, nil
	}
	if !offersMatch(a.Offer, b.Offer) || !validGroups(b.Groups) || b.Pending < 0 {
		return nil, mismatchedBaseline, nil
	}
	names := map[string]bool{}
	for _, name := range slices.Concat(a.Groups, b.Groups) {
		names[name] = true
	}
	fallback := a.Fallback
	if fallback == "" {
		fallback = b.Fallback
	}
	// Earlier V3 builds only know the assets in changed groups.
	if fallback == "" && len(names) > 0 && !b.Offer.AssetLookup {
		fallback = noAssetLookup
	}
	return &incrementalPlan{
		local: version, remote: b.Offer.Version, common: a.Offer.Common, full: fallback != "",
		groups: slices.Sorted(maps.Keys(names)), pending: a.Pending + b.Pending,
	}, fallback, nil
}

func validGroups(names []string) bool {
	if len(names) > maxRoundRecords {
		return false
	}
	for _, name := range names {
		if name == "library" || name == "settings" {
			continue
		}
		if !strings.HasPrefix(name, "book:") || len(name) != len("book:")+40 {
			return false
		}
		if _, err := hex.DecodeString(strings.TrimPrefix(name, "book:")); err != nil {
			return false
		}
	}
	return true
}

func filterGroups(g groups, names []string) groups {
	out := groups{}
	for _, name := range names {
		if raw := g[name]; raw != nil {
			out[name] = raw
		}
	}
	return out
}

type scopedSummaryRequest struct {
	Version, Common string
	Groups          []string
	Full            bool
}

func (s *Service) serveScopedSummary(ctx context.Context, secret []byte, raw json.RawMessage) (snapshotSummary, error) {
	var request scopedSummaryRequest
	if err := json.Unmarshal(raw, &request); err != nil || !validGroups(request.Groups) {
		return snapshotSummary{}, errors.New("无效的增量摘要范围")
	}
	version, err := database.CurrentVersion(ctx)
	if err != nil || version.String() != request.Version {
		return snapshotSummary{}, err
	}
	g, metrics, err := s.cached(ctx, secret, version)
	if err != nil {
		return snapshotSummary{}, err
	}
	if !request.Full {
		g = filterGroups(g, request.Groups)
	}
	var matched map[string]bool
	if g["settings"] != nil {
		matched, err = configurationMatch(ctx, network.PeerFromContext(ctx), request.Common, request.Version)
		if errors.Is(err, database.ErrPreviewStale) || errors.Is(err, database.ErrSyncBaselineUnavailable) {
			return snapshotSummary{}, nil
		}
		if err != nil {
			return snapshotSummary{}, err
		}
	}
	return snapshotSummary{Summary: g.summary(), Version: request.Version, Metrics: metrics, Configuration: matched}, nil
}

// Asset queries are bound to the same TLS connection and immutable snapshot
// as the manifests. Never consult a newer live index or send the entire set.
type assetQuery struct {
	Version string
	Hashes  []string
}

type assetReply struct {
	Present []bool
	Stale   bool
}

func (s *Service) assetPresence(secret []byte, q assetQuery) (assetReply, error) {
	if q.Version == "" || len(q.Hashes) == 0 || len(q.Hashes) > manifestPageRecords {
		return assetReply{}, errors.New("无效的附件核对范围")
	}
	key := digest(secret) + ":" + q.Version
	s.mu.Lock()
	snapshot, ok := s.caches[key]
	s.mu.Unlock()
	if !ok || time.Since(snapshot.created) > snapshotCacheTTL {
		return assetReply{Stale: true}, nil
	}
	reply := assetReply{Present: make([]bool, len(q.Hashes))}
	for i, hash := range q.Hashes {
		if len(hash) != 64 {
			return assetReply{}, errors.New("无效的附件哈希")
		}
		if _, err := hex.DecodeString(hash); err != nil {
			return assetReply{}, errors.New("无效的附件哈希")
		}
		_, reply.Present[i] = snapshot.assets[hash]
	}
	return reply, nil
}

func countSnapshotAssets(ctx context.Context, version string, lookup func(assetQuery) (assetReply, error)) assetCounter {
	return func(candidates map[string]int64) (int64, error) {
		var total int64
		for hashes := range slices.Chunk(slices.Sorted(maps.Keys(candidates)), manifestPageRecords) {
			if err := ctx.Err(); err != nil {
				return 0, err
			}
			reply, err := lookup(assetQuery{Version: version, Hashes: hashes})
			if err != nil {
				return 0, err
			}
			if reply.Stale {
				return 0, errPagedStale
			}
			if len(reply.Present) != len(hashes) {
				return 0, errors.New("附件核对结果数量不符")
			}
			for i, present := range reply.Present {
				if !present {
					total += candidates[hashes[i]]
				}
			}
		}
		return total, nil
	}
}
