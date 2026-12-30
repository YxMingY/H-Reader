// Package syncer compares snapshots over an authenticated device connection.
package syncer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"hreader/services/database"
	"hreader/services/exchange"
	"hreader/services/network"
)

type Counts struct {
	Added, Updated, Deleted int
}

type Direction struct {
	ByType            map[string]Counts
	Branches, Skipped int
	AttachmentBytes   int64
	KeyConflicts      []exchange.Conflict
}

type Preview struct {
	Local, Remote               Direction
	LocalSummary, RemoteSummary string
	LocalVersion, RemoteVersion string
	Diagnostics                 Diagnostics
	Confirmation                string                       `json:",omitempty"`
	ChoiceProfiles              []string                     `json:",omitempty"`
	DefaultSyncAvailable        bool                         `json:",omitempty"`
	ChoiceDetails               map[string]ChoiceDescription `json:",omitempty"`
}

type Diagnostics struct {
	RoundID           string
	Attempts          int
	LocalMetrics      SnapshotMetrics
	RemoteMetrics     SnapshotMetrics
	LocalMS           int64
	RemoteMS          int64
	CompareMS         int64
	ValidateMS        int64
	ElapsedMS         int64
	SentBytes         uint64
	ReceivedBytes     uint64
	PeerSentBytes     uint64
	PeerReceivedBytes uint64
	CacheHit          bool
	Mode              string
	Fallback          string
	ManifestPages     int
	BodyPages         int
	BodyRecords       int
	Pending           int64
}

type transfer struct {
	Source summary
	Target summary
	Groups groups
}

type snapshotSummary struct {
	Summary       summary
	Version       string
	Metrics       SnapshotMetrics
	Configuration map[string]bool `json:",omitempty"`
}

func (m *SnapshotMetrics) add(other SnapshotMetrics) {
	m.Snapshots += other.Snapshots
	m.CacheHits += other.CacheHits
	m.ReadMS += other.ReadMS
	m.SnapshotMS += other.SnapshotMS
	m.SerializeMS += other.SerializeMS
}

type comparison struct {
	Metrics SnapshotMetrics
	Groups  groups
	Changes Direction
}

func summaryID(s summary) string {
	body, _ := json.Marshal(s)
	return digest(body)
}

func differences(source groups, target summary) groups {
	out := groups{}
	for name, body := range source {
		if target[name] != digest(body) {
			out[name] = body
		}
	}
	return out
}

func combine(local groups, expected summary, received groups) (groups, error) {
	if len(received) > len(expected) {
		return nil, errors.New("收到多余的同步分组")
	}
	out := groups{}
	for name, hash := range expected {
		b, ok := received[name]
		if !ok {
			b = local[name]
		}
		if b == nil || digest(b) != hash {
			return nil, errors.New("同步分组与摘要不符")
		}
		out[name] = b
	}
	for name := range received {
		if _, ok := expected[name]; !ok {
			return nil, errors.New("收到未知的同步分组")
		}
	}
	return out, nil
}

func compare(local, remote groups) (Direction, error) {
	return compareWith(local, remote, exchange.Options{}, nil)
}

type assetCounter func(map[string]int64) (int64, error)

func compareWith(local, remote groups, options exchange.Options, countMissing assetCounter) (Direction, error) {
	a, have, err := local.unpack()
	if err != nil {
		return Direction{}, err
	}
	b, incoming, err := remote.unpack()
	if err != nil {
		return Direction{}, err
	}
	p, err := exchange.Merge(a, b, options)
	if err != nil {
		return Direction{}, err
	}
	result := Direction{ByType: map[string]Counts{}, Branches: p.Branches, Skipped: p.Skipped, KeyConflicts: p.Conflicts}
	for i := range result.KeyConflicts {
		c := &result.KeyConflicts[i]
		if c.LocalHint != "未设置" && c.LocalHint != "已删除" {
			c.LocalHint = "••••"
		}
		if c.OtherHint != "未设置" && c.OtherHint != "已删除" {
			c.OtherHint = "••••"
		}
	}
	candidates := make(map[string]int64)
	for _, keys := range [][]exchange.Key{p.Added, p.Updated} {
		for _, key := range keys {
			if key.Entity != "chat_sessions" {
				continue
			}
			for _, hash := range p.Result.Chats[key.ID].Assets {
				if _, exists := have[hash]; !exists {
					candidates[hash] = incoming[hash]
				}
			}
		}
	}
	if countMissing != nil && len(candidates) > 0 {
		// A different book outside the incremental scope may already own a candidate.
		result.AttachmentBytes, err = countMissing(candidates)
		if err != nil {
			return Direction{}, err
		}
	} else {
		for _, size := range candidates {
			result.AttachmentBytes += size
		}
	}
	for i, keys := range [][]exchange.Key{p.Added, p.Updated, p.Deleted} {
		for _, key := range keys {
			counts := result.ByType[key.Entity]
			switch i {
			case 0:
				counts.Added++
			case 1:
				counts.Updated++
			case 2:
				counts.Deleted++
			}
			result.ByType[key.Entity] = counts
		}
	}
	return result, nil
}

// Service handles the same read-only operations on either side of the link.
type Service struct {
	load           func(context.Context, []byte) (groups, error)
	mu             sync.Mutex
	caches         map[string]cachedSnapshot
	builds         map[string]*snapshotBuild
	writePreviews  map[string]writePreview
	preparedWrites map[string]preparedWrite
	onWrite        func(WriteNotice)
	automatic      *AutomaticScheduler
}

type cachedSnapshot struct {
	assets  map[string]int64
	groups  groups
	version string
	metrics SnapshotMetrics
	created time.Time
	indexes map[string]*recordIndex
}

type snapshotBuild struct {
	assets  map[string]int64
	done    chan struct{}
	groups  groups
	metrics SnapshotMetrics
	err     error
}

const (
	maxCachedSnapshots = 4
	snapshotCacheTTL   = 2 * time.Minute
)

func New() *Service {
	return &Service{
		load:   capture,
		caches: map[string]cachedSnapshot{},
		builds: map[string]*snapshotBuild{},
	}
}

func (s *Service) Handle(ctx context.Context, secret []byte, method string, data json.RawMessage) (any, error) {
	ch := network.ChannelFromContext(ctx)
	if ch != nil && !ch.SyncAllowed() {
		return nil, network.ErrSyncWriteUnavailable
	}
	ctx = withSettingsProtocol(ctx, ch)
	switch method {
	case "defaultSync.state":
		return s.serveDefaultSync(ctx, network.ChannelFromContext(ctx), data)
	case "write.stage", "write.status", "write.ready", "write.commit", "write.confirm", "write.recompare":
		var req roundCommand
		if json.Unmarshal(data, &req) != nil {
			return nil, errInvalidConfirmation
		}
		status, err := s.handleRound(ctx, network.ChannelFromContext(ctx), method, req)
		return status, safeWriteError(err)
	case "write.asset", "write.credentials":
		ch := network.ChannelFromContext(ctx)
		if ch == nil || ch.WriteVersion() == 0 {
			return nil, network.ErrSyncWriteUnavailable
		}
		if method == "write.asset" {
			var req assetBlock
			if json.Unmarshal(data, &req) != nil {
				return nil, errWriteAsset
			}
			return s.serveAsset(ctx, ch, req)
		}
		var req credentialRequest
		if json.Unmarshal(data, &req) != nil {
			return nil, errWriteCredential
		}
		return s.serveCredentials(ctx, ch, req)
	case "write.plan":
		return nil, network.ErrSyncWriteUnavailable
	case treePlanRPC:
		ch := network.ChannelFromContext(ctx)
		if ch == nil || ch.WriteVersion() == 0 {
			return nil, network.ErrSyncWriteUnavailable
		}
		var req writeRequest
		if json.Unmarshal(data, &req) != nil {
			return nil, errInvalidConfirmation
		}
		return s.serveWritePlan(ctx, ch, req)
	case "preview.assetPresence":
		var req assetQuery
		if err := json.Unmarshal(data, &req); err != nil {
			return nil, err
		}
		return s.assetPresence(secret, req)
	case "preview.incremental":
		return s.serveIncremental(ctx, data)
	case "preview.scopeSummary":
		return s.serveScopedSummary(ctx, secret, data)
	case "preview.manifest":
		return s.serveManifest(ctx, secret, data)
	case "preview.bodies":
		return s.serveBodies(ctx, secret, data)
	case "version":
		if s.caches == nil {
			return nil, errors.New("对方无法读取同步版本")
		}
		v, err := database.CurrentVersion(ctx)
		if string(data) == "true" && defaultSyncCapable(network.ChannelFromContext(ctx)) {
			return activityVersion{Version: v, Answering: answerDigests()}, err
		}
		return v, err
	case "summary":
		g, v, metrics, err := s.snapshot(ctx, secret)
		if err != nil {
			return nil, errors.New("对方无法读取同步快照")
		}
		// V1 sends null and expects the bare summary. V2 requests metadata.
		if string(data) == "true" {
			return snapshotSummary{Summary: g.summary(), Version: v, Metrics: metrics}, nil
		}
		return g.summary(), nil
	case "compare":
		var req transfer
		if err := json.Unmarshal(data, &req); err != nil {
			return nil, errors.New("无效的同步请求")
		}
		g, _, metrics, err := s.snapshot(ctx, secret)
		if err != nil {
			return nil, errors.New("对方无法读取同步快照")
		}
		if !maps.Equal(req.Target, g.summary()) {
			return comparison{Metrics: metrics}, nil
		}
		remote, err := combine(g, req.Source, req.Groups)
		if err != nil {
			return nil, err
		}
		d, err := compare(g, remote)
		if err != nil {
			return nil, errors.New("对方无法比较同步快照")
		}
		return comparison{Groups: differences(g, req.Source), Changes: d, Metrics: metrics}, nil
	default:
		return nil, errors.New("不支持的同步请求")
	}
}

// Bind the version to the captured groups before waiting for the peer.
// TLS exporter material is unique per connection and shared by both directions.
func (s *Service) snapshot(ctx context.Context, secret []byte) (groups, string, SnapshotMetrics, error) {
	if s.caches == nil {
		g, e := s.load(ctx, secret)
		return g, "", SnapshotMetrics{}, e
	}
	v, err := database.CurrentVersion(ctx)
	if err != nil {
		return nil, "", SnapshotMetrics{}, err
	}
	g, m, err := s.cached(ctx, secret, v)
	return g, v.String(), m, err
}

func (s *Service) cached(ctx context.Context, secret []byte, version database.Version) (groups, SnapshotMetrics, error) {
	key := digest(secret) + ":" + version.String()
	s.mu.Lock()
	if cached, ok := s.caches[key]; ok && time.Since(cached.created) <= snapshotCacheTTL {
		s.mu.Unlock()
		return cached.groups, SnapshotMetrics{CacheHits: 1}, nil
	}
	if build := s.builds[key]; build != nil {
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, SnapshotMetrics{}, ctx.Err()
		case <-build.done:
			return build.groups, build.metrics, build.err
		}
	}
	if len(s.caches) >= maxCachedSnapshots {
		pruneCaches(s.caches, maxCachedSnapshots-1)
	}
	build := &snapshotBuild{done: make(chan struct{})}
	s.builds[key] = build
	s.mu.Unlock()
	build.groups, build.assets, build.metrics, build.err = captureMeasured(ctx, secret)
	if build.err == nil {
		after, versionErr := database.CurrentVersion(ctx)
		if versionErr != nil {
			build.err = versionErr
		} else if after != version {
			build.err = errors.New("本机数据已变化，请重新预览")
		}
	}
	s.mu.Lock()
	delete(s.builds, key)
	if build.err == nil {
		build.err = ctx.Err()
	}
	if build.err == nil {
		s.caches[key] = cachedSnapshot{groups: build.groups, assets: build.assets, version: version.String(), metrics: build.metrics, created: time.Now(), indexes: map[string]*recordIndex{}}
		pruneCaches(s.caches, maxCachedSnapshots)
	}
	close(build.done)
	s.mu.Unlock()
	return build.groups, build.metrics, build.err
}

func (s *Service) Preview(ctx context.Context, ch *network.Channel) (Preview, error) {
	if s.automatic != nil {
		s.automatic.pausePreparation(ch)
	}
	return s.preview(ctx, ch, false, false)
}

func (s *Service) preview(ctx context.Context, ch *network.Channel, automatic, onlyIncremental bool) (Preview, error) {
	ctx = withSettingsProtocol(ctx, ch)
	started := time.Now()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	finish, err := ch.BeginComparison(ctx)
	if err != nil {
		return Preview{}, err
	}
	defer finish()
	secret := ch.KeyDigestSecret()
	roundID := ch.NewTransferRoundID()
	endRound := ch.BeginTransferRound(roundID)
	defer endRound()
	diagnostics := Diagnostics{RoundID: roundID, Mode: "分页核对"}
	if ch.PreviewVersion() < 3 {
		diagnostics.Mode = "分组核对"
		diagnostics.Fallback = "对方版本不支持分页"
	}
	for attempt := 0; attempt < 3; attempt++ {
		diagnostics.Attempts = attempt + 1
		var incremental *incrementalPlan
		if ch.PreviewVersion() >= 3 {
			var fallback string
			incremental, fallback, err = s.incremental(ctx, ch)
			if errors.Is(err, errPagedStale) {
				continue
			}
			if err != nil {
				return Preview{}, err
			}
			diagnostics.Mode, diagnostics.Fallback, diagnostics.Pending = "分页核对", fallback, 0
			if onlyIncremental && (incremental == nil || incremental.full) {
				return finishPreview(ctx, ch, Preview{}, diagnostics, started, endRound), nil
			}
			if incremental != nil {
				count, err := database.ReadSyncPendingCount(ctx, roundKey(ch, writeRef{}))
				if err != nil {
					return Preview{}, errors.New("无法核对待处理配置，请稍后重试")
				}
				diagnostics.Pending = int64(count)
				if !automatic && (incremental.pending > 0 || diagnostics.Pending > 0) && !slices.Contains(incremental.groups, "settings") {
					incremental.groups = append(incremental.groups, "settings")
					slices.Sort(incremental.groups)
				}
			}
			if incremental != nil && !incremental.full {
				diagnostics.Mode = "增量核对"
				if len(incremental.groups) == 0 {
					fresh, currentErr := s.current(ctx, ch, "", "", incremental.local.String(), incremental.remote.String(), nil)
					if currentErr != nil {
						return Preview{}, currentErr
					}
					if !fresh {
						continue
					}
					empty := Direction{ByType: map[string]Counts{}}
					result := Preview{Local: empty, Remote: empty, LocalVersion: incremental.local.String(), RemoteVersion: incremental.remote.String()}
					s.rememberWritePreview(ctx, ch, &result, nil, nil, incremental, exchange.Options{}, automatic, nil)
					return finishPreview(ctx, ch, result, diagnostics, started, endRound), nil
				}
			}
		}
		type snapshotResult struct {
			version string
			elapsed int64
			groups  groups
			metrics SnapshotMetrics
			err     error
		}
		localStart := time.Now()
		localReady := make(chan snapshotResult, 1)
		go func() {
			local, v, metrics, err := s.snapshot(ctx, secret)
			localReady <- snapshotResult{v, time.Since(localStart).Milliseconds(), local, metrics, err}
		}()
		remoteStart := time.Now()
		var peer snapshotSummary
		var err error
		if incremental != nil {
			err = ch.Call(ctx, "preview.scopeSummary", scopedSummaryRequest{
				Version: incremental.remote.String(), Common: incremental.common, Groups: incremental.groups, Full: incremental.full,
			}, &peer)
		} else if ch.PreviewVersion() >= 2 {
			err = ch.Call(ctx, "summary", true, &peer)
		} else {
			err = ch.Call(ctx, "summary", nil, &peer.Summary)
		}
		diagnostics.RemoteMS += time.Since(remoteStart).Milliseconds()
		diagnostics.RemoteMetrics.add(peer.Metrics)
		b := peer.Summary
		localResult := <-localReady
		diagnostics.LocalMS += localResult.elapsed
		diagnostics.LocalMetrics.add(localResult.metrics)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return Preview{}, errors.New("同步预览已取消或超时，可重新尝试")
			}
			return Preview{}, err
		}
		if localResult.err != nil {
			return Preview{}, localResult.err
		}
		local := localResult.groups
		var options exchange.Options
		if incremental != nil {
			if localResult.version != incremental.local.String() || peer.Version != incremental.remote.String() {
				continue
			}
			if !incremental.full {
				local = filterGroups(local, incremental.groups)
			}
			if local["settings"] != nil {
				self, other := ch.PeerIdentities()
				options.LocalSettings, err = configurationMatch(ctx, network.AuthenticatedPair{Local: self, Peer: other}, incremental.common, localResult.version)
				if errors.Is(err, database.ErrPreviewStale) || errors.Is(err, database.ErrSyncBaselineUnavailable) {
					continue
				}
				if err != nil {
					return Preview{}, err
				}
				options.OtherSettings = peer.Configuration
			}
		}
		a := local.summary()
		compareStart := time.Now()
		var remote groups
		var other Direction
		var localAssets, remoteAssets assetCounter
		if incremental != nil && !incremental.full {
			localAssets = countSnapshotAssets(ctx, localResult.version, func(q assetQuery) (assetReply, error) {
				return s.assetPresence(secret, q)
			})
			remoteAssets = countSnapshotAssets(ctx, peer.Version, func(q assetQuery) (assetReply, error) {
				var reply assetReply
				err := ch.Call(ctx, "preview.assetPresence", q, &reply)
				return reply, err
			})
		}
		if ch.PreviewVersion() >= 3 {
			var stats pageStats
			remote, stats, err = pagedGroups(ctx, ch.Call, local, a, peer)
			diagnostics.ManifestPages += stats.ManifestPages
			diagnostics.BodyPages += stats.BodyPages
			diagnostics.BodyRecords += stats.BodyRecords
			diagnostics.RemoteMetrics.add(stats.Metrics)
			if errors.Is(err, errPagedStale) {
				continue
			}
			if err != nil {
				return Preview{}, err
			}
			options.DeferProgress = sharedReading(localResult.version, peer.Version)
			other, err = compareWith(remote, local, exchange.Options{DeferProgress: options.DeferProgress, LocalSettings: options.OtherSettings, OtherSettings: options.LocalSettings}, remoteAssets)
		} else {
			var res comparison
			if err = ch.Call(ctx, "compare", transfer{a, b, differences(local, b)}, &res); err != nil {
				return Preview{}, err
			}
			diagnostics.RemoteMetrics.add(res.Metrics)
			if res.Groups == nil {
				continue
			}
			remote, err = combine(local, b, res.Groups)
			other = res.Changes
		}
		var d Direction
		if err == nil {
			d, err = compareWith(local, remote, options, localAssets)
		}
		if errors.Is(err, errPagedStale) {
			continue
		}
		if err != nil {
			return Preview{}, err
		}
		diagnostics.CompareMS += time.Since(compareStart).Milliseconds()
		validateStart := time.Now()
		var activity *activityVersion
		if automatic {
			activity = &activityVersion{}
		}
		fresh, err := s.current(ctx, ch, summaryID(a), summaryID(b), localResult.version, peer.Version, activity)
		diagnostics.ValidateMS += time.Since(validateStart).Milliseconds()
		if err != nil {
			return Preview{}, err
		}
		if fresh {
			result := Preview{Local: d, Remote: other, LocalSummary: summaryID(a), RemoteSummary: summaryID(b), LocalVersion: localResult.version, RemoteVersion: peer.Version}
			s.rememberWritePreview(ctx, ch, &result, local, remote, incremental, options, automatic, activity)
			return finishPreview(ctx, ch, result, diagnostics, started, endRound), nil
		}
	}
	return Preview{}, errors.New("两端数据仍在变化，请稍后重试")
}

func finishPreview(ctx context.Context, ch *network.Channel, result Preview, diagnostics Diagnostics, started time.Time, endRound func()) Preview {
	diagnostics.ElapsedMS = time.Since(started).Milliseconds()
	stats := ch.RoundTransferStats(diagnostics.RoundID)
	diagnostics.SentBytes, diagnostics.ReceivedBytes = stats.SentBytes, stats.ReceivedBytes
	endRound()
	if ch.PreviewVersion() >= 2 {
		if peer, err := ch.PeerRoundTransferStats(ctx, diagnostics.RoundID); err == nil {
			diagnostics.PeerSentBytes, diagnostics.PeerReceivedBytes = peer.SentBytes, peer.ReceivedBytes
		}
	}
	result.Diagnostics = diagnostics
	return result
}

func pruneCaches(caches map[string]cachedSnapshot, capacity int) {
	for len(caches) > capacity {
		oldestKey := ""
		var oldest time.Time
		for key, cached := range caches {
			if oldestKey == "" || cached.created.Before(oldest) {
				oldestKey, oldest = key, cached.created
			}
		}
		delete(caches, oldestKey)
	}
}

func (s *Service) Current(ctx context.Context, ch *network.Channel, local, remote, localVersion, remoteVersion string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	finish, err := ch.BeginPreviewContext(ctx)
	if err != nil {
		return false, err
	}
	defer finish()
	return s.current(ctx, ch, local, remote, localVersion, remoteVersion, nil)
}

func (s *Service) current(ctx context.Context, ch *network.Channel, local, remote, localVersion, remoteVersion string, activity *activityVersion) (bool, error) {
	now, err := database.CurrentVersion(ctx)
	if err != nil {
		return false, err
	}
	if localVersion != "" && now.String() != localVersion {
		return false, nil
	}
	if ch.PreviewVersion() >= 2 {
		var other activityVersion
		if err := ch.Call(ctx, "version", activity != nil, &other); err != nil {
			return false, err
		}
		if remoteVersion == "" || other.String() != remoteVersion {
			return false, nil
		}
		if activity != nil {
			*activity = other
		}
		// The local profile may have changed while the peer was checking.
		after, err := database.CurrentVersion(ctx)
		return err == nil && after == now, err
	}
	if s.cachedSummary(ch, now) != local {
		return false, nil
	}
	var other summary
	if err := ch.Call(ctx, "summary", nil, &other); err != nil {
		return false, err
	}
	if summaryID(other) != remote {
		return false, nil
	}
	after, err := database.CurrentVersion(ctx)
	return err == nil && after == now, err
}

func (s *Service) cachedSummary(ch *network.Channel, version database.Version) string {
	prefix := digest(ch.KeyDigestSecret()) + ":"
	key := prefix + version.String()
	s.mu.Lock()
	defer s.mu.Unlock()
	if cached, ok := s.caches[key]; ok {
		return summaryID(cached.groups.summary())
	}
	return ""
}

func (s *Service) Invalidate(ch *network.Channel) {
	prefix := digest(ch.KeyDigestSecret()) + ":"
	s.mu.Lock()
	defer s.mu.Unlock()
	for key := range s.caches {
		if strings.HasPrefix(key, prefix) {
			delete(s.caches, key)
		}
	}
}

func (s *Service) InvalidateAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.caches = map[string]cachedSnapshot{}
}

func (s *Service) syntheticSnapshot(state exchange.State) (groups, SnapshotMetrics, error) {
	version := digest([]byte(fmt.Sprintf("synthetic:%d", len(state.Records))))
	key := "synthetic:" + version
	s.mu.Lock()
	if cached, ok := s.caches[key]; ok && time.Since(cached.created) <= snapshotCacheTTL {
		s.mu.Unlock()
		return cached.groups, SnapshotMetrics{CacheHits: 1}, nil
	}
	s.mu.Unlock()
	started := time.Now()
	packed, err := pack(state, nil, []byte("synthetic benchmark secret"))
	metrics := SnapshotMetrics{Snapshots: 1, SerializeMS: time.Since(started).Milliseconds()}
	if err != nil {
		return nil, metrics, err
	}
	s.mu.Lock()
	s.caches[key] = cachedSnapshot{groups: packed, version: version, metrics: metrics, created: time.Now()}
	pruneCaches(s.caches, maxCachedSnapshots)
	s.mu.Unlock()
	return packed, metrics, nil
}
