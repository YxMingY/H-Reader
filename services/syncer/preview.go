// Package syncer compares snapshots over an authenticated device connection.
package syncer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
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
}

type transfer struct {
	Source summary
	Target summary
	Groups groups
}

type comparison struct {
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
	a, have, err := local.unpack()
	if err != nil {
		return Direction{}, err
	}
	b, incoming, err := remote.unpack()
	if err != nil {
		return Direction{}, err
	}
	p, err := exchange.Merge(a, b, exchange.Options{})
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
	seen := map[string]bool{}
	for _, keys := range [][]exchange.Key{p.Added, p.Updated} {
		for _, key := range keys {
			if key.Entity != "chat_sessions" {
				continue
			}
			for _, hash := range p.Result.Chats[key.ID].Assets {
				if _, exists := have[hash]; !exists && !seen[hash] {
					result.AttachmentBytes += incoming[hash]
					seen[hash] = true
				}
			}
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
	load   func(context.Context, []byte) (groups, error)
	mu     sync.Mutex
	caches map[string]cachedSnapshot
	builds map[string]*snapshotBuild
}

type cachedSnapshot struct {
	groups  groups
	version string
	metrics SnapshotMetrics
	created time.Time
}

type snapshotBuild struct {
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
	switch method {
	case "version":
		if s.caches == nil {
			return nil, errors.New("对方无法读取同步版本")
		}
		return database.CurrentVersion(ctx)
	case "metrics":
		if s.caches == nil {
			return SnapshotMetrics{}, nil
		}
		_, metrics, err := s.remoteSnapshot(ctx, secret)
		return metrics, err
	case "summary":
		var g groups
		var err error
		if s.caches == nil {
			g, err = s.load(ctx, secret)
		} else {
			g, _, err = s.remoteSnapshot(ctx, secret)
		}
		if err != nil {
			return nil, errors.New("对方无法读取同步快照")
		}
		return g.summary(), nil
	case "compare":
		var req transfer
		if err := json.Unmarshal(data, &req); err != nil {
			return nil, errors.New("无效的同步请求")
		}
		var g groups
		var err error
		if s.caches == nil {
			g, err = s.load(ctx, secret)
		} else {
			g, _, err = s.remoteSnapshot(ctx, secret)
		}
		if err != nil {
			return nil, errors.New("对方无法读取同步快照")
		}
		if !maps.Equal(req.Target, g.summary()) {
			return comparison{}, nil
		}
		remote, err := combine(g, req.Source, req.Groups)
		if err != nil {
			return nil, err
		}
		d, err := compare(g, remote)
		if err != nil {
			return nil, errors.New("对方无法比较同步快照")
		}
		return comparison{differences(g, req.Source), d}, nil
	default:
		return nil, errors.New("不支持的同步请求")
	}
}

func (s *Service) remoteSnapshot(ctx context.Context, secret []byte) (groups, SnapshotMetrics, error) {
	version, err := database.CurrentVersion(ctx)
	if err != nil {
		return nil, SnapshotMetrics{}, err
	}
	sum := sha256.Sum256(secret)
	key := fmt.Sprintf("remote:%s:%s", hex.EncodeToString(sum[:]), version.String())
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
	build.groups, build.metrics, build.err = captureMeasured(ctx, secret)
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
		s.caches[key] = cachedSnapshot{groups: build.groups, version: version.String(), metrics: build.metrics, created: time.Now()}
		pruneCaches(s.caches, maxCachedSnapshots)
	}
	close(build.done)
	s.mu.Unlock()
	return build.groups, build.metrics, build.err
}

func (s *Service) Preview(ctx context.Context, ch *network.Channel) (Preview, error) {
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
	diagnostics := Diagnostics{RoundID: roundID}
	for attempt := 0; attempt < 3; attempt++ {
		diagnostics.Attempts = attempt + 1
		type snapshotResult struct {
			groups  groups
			metrics SnapshotMetrics
			err     error
		}
		localStart := time.Now()
		localReady := make(chan snapshotResult, 1)
		go func() {
			local, metrics, err := s.snapshot(ctx, ch, secret)
			localReady <- snapshotResult{local, metrics, err}
		}()
		remoteStart := time.Now()
		var b summary
		err := ch.Call(ctx, "summary", nil, &b)
		localResult := <-localReady
		diagnostics.LocalMS += time.Since(localStart).Milliseconds()
		diagnostics.LocalMetrics.Snapshots += localResult.metrics.Snapshots
		diagnostics.LocalMetrics.CacheHits += localResult.metrics.CacheHits
		diagnostics.LocalMetrics.SnapshotMS += localResult.metrics.SnapshotMS
		diagnostics.LocalMetrics.ReadMS += localResult.metrics.ReadMS
		diagnostics.LocalMetrics.SerializeMS += localResult.metrics.SerializeMS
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
		localVersion, err := database.CurrentVersion(ctx)
		if err != nil {
			return Preview{}, err
		}
		a := local.summary()
		diagnostics.RemoteMS += time.Since(remoteStart).Milliseconds()
		var remoteVersion database.Version
		if ch.PreviewVersion() >= 2 {
			if err = ch.Call(ctx, "version", nil, &remoteVersion); err != nil {
				return Preview{}, err
			}
		}
		compareStart := time.Now()
		var res comparison
		if err = ch.Call(ctx, "compare", transfer{a, b, differences(local, b)}, &res); err != nil {
			return Preview{}, err
		}
		diagnostics.CompareMS += time.Since(compareStart).Milliseconds()
		if ch.PreviewVersion() >= 2 {
			_ = ch.Call(ctx, "metrics", nil, &diagnostics.RemoteMetrics)
		}
		if res.Groups == nil {
			continue
		}
		remote, err := combine(local, b, res.Groups)
		if err != nil {
			return Preview{}, err
		}
		d, err := compare(local, remote)
		if err != nil {
			return Preview{}, err
		}
		validateStart := time.Now()
		fresh, err := s.current(ctx, ch, summaryID(a), summaryID(b), localVersion.String(), remoteVersion.String())
		diagnostics.ValidateMS += time.Since(validateStart).Milliseconds()
		if err != nil {
			return Preview{}, err
		}
		if fresh {
			diagnostics.ElapsedMS = time.Since(started).Milliseconds()
			stats := ch.RoundTransferStats(roundID)
			diagnostics.SentBytes = stats.SentBytes
			diagnostics.ReceivedBytes = stats.ReceivedBytes
			endRound()
			if peer, peerErr := ch.PeerRoundTransferStats(ctx, roundID); peerErr == nil {
				diagnostics.PeerSentBytes = peer.SentBytes
				diagnostics.PeerReceivedBytes = peer.ReceivedBytes
			}
			return Preview{Local: d, Remote: res.Changes, LocalSummary: summaryID(a), RemoteSummary: summaryID(b), LocalVersion: localVersion.String(), RemoteVersion: remoteVersion.String(), Diagnostics: diagnostics}, nil
		}
	}
	return Preview{}, errors.New("两端数据仍在变化，请稍后重试")
}

func (s *Service) snapshot(ctx context.Context, ch *network.Channel, secret []byte) (groups, SnapshotMetrics, error) {
	version, err := database.CurrentVersion(ctx)
	if err != nil {
		return nil, SnapshotMetrics{}, err
	}
	key := fmt.Sprintf("%p:%d:%s", ch, ch.PreviewVersion(), version.String())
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
	build.groups, build.metrics, build.err = captureMeasured(ctx, secret)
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
		s.caches[key] = cachedSnapshot{groups: build.groups, version: version.String(), metrics: build.metrics, created: time.Now()}
		pruneCaches(s.caches, maxCachedSnapshots)
	}
	close(build.done)
	s.mu.Unlock()
	return build.groups, build.metrics, build.err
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
	finish, err := ch.BeginPreview()
	if err != nil {
		return false, err
	}
	defer finish()
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	return s.current(ctx, ch, local, remote, localVersion, remoteVersion)
}

func (s *Service) current(ctx context.Context, ch *network.Channel, local, remote, localVersion, remoteVersion string) (bool, error) {
	now, err := database.CurrentVersion(ctx)
	if err != nil {
		return false, err
	}
	if localVersion != "" && now.String() != localVersion {
		return false, nil
	}
	if ch.PreviewVersion() >= 2 {
		var other database.Version
		if err := ch.Call(ctx, "version", nil, &other); err != nil {
			return false, err
		}
		return remoteVersion != "" && other.String() == remoteVersion, nil
	}
	if s.cachedSummary(ch, now) != local {
		return false, nil
	}
	var other summary
	if err := ch.Call(ctx, "summary", nil, &other); err != nil {
		return false, err
	}
	return summaryID(other) == remote, nil
}

func (s *Service) cachedSummary(ch *network.Channel, version database.Version) string {
	prefix := fmt.Sprintf("%p:%d:", ch, ch.PreviewVersion())
	key := prefix + version.String()
	s.mu.Lock()
	defer s.mu.Unlock()
	if cached, ok := s.caches[key]; ok {
		return summaryID(cached.groups.summary())
	}
	return ""
}

func (s *Service) Invalidate(ch *network.Channel) {
	prefix := fmt.Sprintf("%p:", ch)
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
