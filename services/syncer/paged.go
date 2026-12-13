package syncer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"hreader/services/database"
	"hreader/services/exchange"
)

const (
	manifestPageRecords = 128
	manifestPageBytes   = 48 << 10
	bodyPageBytes       = 96 << 10
	maxRecordBytes      = 64 << 20
	maxRoundBodyBytes   = 128 << 20
	maxRoundRecords     = 250_000
)

var errPagedStale = errors.New("同步续页版本过期")

type entryID struct {
	Type     string `json:"t"`
	Entity   string `json:"e,omitempty"`
	ID       string `json:"i"`
	Fork     string `json:"f,omitempty"`
	Position int    `json:"p,omitempty"`
}

type manifestEntry struct {
	ID    entryID
	Hash  string
	Bytes int
}

type indexedRecord struct {
	manifestEntry
	body []byte
}

type recordIndex struct {
	hash    string
	records []indexedRecord
	byID    map[entryID]int
}

func indexGroup(ctx context.Context, raw json.RawMessage) (*recordIndex, error) {
	idx := &recordIndex{hash: digest(raw), byID: map[entryID]int{}}
	if raw == nil {
		return idx, nil
	}
	var g group
	if err := json.Unmarshal(raw, &g); err != nil {
		return nil, err
	}
	add := func(id entryID, value any) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		payload, err := json.Marshal(value)
		if err != nil {
			return err
		}
		if len(payload) > maxRecordBytes {
			return errors.New("单条同步记录超过 64 MiB")
		}
		if _, exists := idx.byID[id]; exists {
			return errors.New("同步记录标识重复")
		}
		if len(idx.records) >= maxRoundRecords {
			return errors.New("同步记录清单条数超过上限")
		}
		idx.byID[id] = len(idx.records)
		idx.records = append(idx.records, indexedRecord{manifestEntry{id, digest(payload), len(payload)}, payload})
		return nil
	}
	for _, r := range g.Records {
		if err := add(entryID{Type: "record", Entity: r.Key.Entity, ID: r.Key.ID}, r); err != nil {
			return nil, err
		}
	}
	for _, id := range slices.Sorted(maps.Keys(g.Chats)) {
		h := g.Chats[id]
		messages := h.Messages
		h.Messages = h.Messages[:0:0]
		if err := add(entryID{Type: "history", ID: id}, h); err != nil {
			return nil, err
		}
		for i, m := range messages {
			if err := add(entryID{Type: "message", ID: id, Position: i}, m); err != nil {
				return nil, err
			}
		}
	}
	for _, b := range g.Branches {
		if err := add(entryID{Type: "branch", ID: b.Fork.Session, Fork: b.Fork.First}, b); err != nil {
			return nil, err
		}
	}
	for _, hash := range slices.Sorted(maps.Keys(g.Assets)) {
		if err := add(entryID{Type: "asset", ID: hash}, g.Assets[hash]); err != nil {
			return nil, err
		}
	}
	return idx, nil
}

type pageCursor struct {
	Version, Group, Hash string
}

type manifestRequest struct {
	Cursor pageCursor
	After  int
}

type manifestPage struct {
	Entries []manifestEntry
	Next    int
	Stale   bool
	Metrics SnapshotMetrics
}

func (i *recordIndex) manifest(after int) (manifestPage, error) {
	if after < 0 || after > len(i.records) {
		return manifestPage{}, errors.New("无效的同步清单续页位置")
	}
	var page manifestPage
	size := 0
	for _, body := range i.records[after:] {
		encoded, err := json.Marshal(body.manifestEntry)
		if err != nil {
			return manifestPage{}, err
		}
		if len(encoded)+1 > manifestPageBytes {
			return manifestPage{}, errors.New("单条同步清单标识超过页面上限")
		}
		if len(page.Entries) >= manifestPageRecords || size+len(encoded)+1 > manifestPageBytes {
			page.Next = after + len(page.Entries)
			break
		}
		size += len(encoded) + 1
		page.Entries = append(page.Entries, body.manifestEntry)
	}
	return page, nil
}

type bodyRegion struct {
	Entry, Offset, Bytes int
}

type bodyRequest struct {
	Cursor  pageCursor
	Regions []bodyRegion
}

type bodyPage struct {
	Chunks  [][]byte
	Stale   bool
	Metrics SnapshotMetrics
}

func (i *recordIndex) bodies(regions []bodyRegion) (bodyPage, error) {
	if len(regions) == 0 || len(regions) > manifestPageRecords {
		return bodyPage{}, errors.New("无效的同步正文页面条数")
	}
	left := bodyPageBytes
	page := bodyPage{Chunks: make([][]byte, 0, len(regions))}
	for _, r := range regions {
		if r.Entry < 0 || r.Entry >= len(i.records) || r.Offset < 0 || r.Bytes <= 0 || r.Bytes > left {
			return bodyPage{}, errors.New("无效的同步正文范围")
		}
		raw := i.records[r.Entry].body
		if r.Offset > len(raw) || r.Bytes > len(raw)-r.Offset {
			return bodyPage{}, errors.New("同步正文范围超出记录边界")
		}
		page.Chunks = append(page.Chunks, raw[r.Offset:r.Offset+r.Bytes])
		left -= r.Bytes
	}
	return page, nil
}

func (s *Service) pageIndex(ctx context.Context, secret []byte, cursor pageCursor) (*recordIndex, SnapshotMetrics, error) {
	if cursor.Version == "" || cursor.Group == "" || len(cursor.Group) > 64 || len(cursor.Hash) != 64 {
		return nil, SnapshotMetrics{}, errors.New("无效的同步分页范围")
	}
	version, err := database.CurrentVersion(ctx)
	if err != nil {
		return nil, SnapshotMetrics{}, err
	}
	if version.String() != cursor.Version {
		return nil, SnapshotMetrics{}, errPagedStale
	}
	g, metrics, err := s.cached(ctx, secret, version)
	if err != nil {
		return nil, metrics, err
	}
	raw := g[cursor.Group]
	if raw == nil {
		return nil, metrics, errPagedStale
	}
	key := digest(secret) + ":" + cursor.Version
	s.mu.Lock()
	cached, found := s.caches[key]
	idx := cached.indexes[cursor.Group]
	s.mu.Unlock()
	if idx == nil {
		idx, err = indexGroup(ctx, raw)
		if err != nil {
			return nil, metrics, err
		}
		if found {
			s.mu.Lock()
			if current, ok := s.caches[key]; ok && current.indexes != nil {
				current.indexes[cursor.Group] = idx
			}
			s.mu.Unlock()
		}
	}
	if cursor.Hash != idx.hash {
		return nil, metrics, errPagedStale
	}
	return idx, metrics, nil
}

func (s *Service) serveManifest(ctx context.Context, secret []byte, raw json.RawMessage) (manifestPage, error) {
	var req manifestRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return manifestPage{}, err
	}
	idx, metrics, err := s.pageIndex(ctx, secret, req.Cursor)
	if errors.Is(err, errPagedStale) {
		return manifestPage{Stale: true, Metrics: metrics}, nil
	}
	if err != nil {
		return manifestPage{}, err
	}
	page, err := idx.manifest(req.After)
	page.Metrics = metrics
	return page, err
}

func (s *Service) serveBodies(ctx context.Context, secret []byte, raw json.RawMessage) (bodyPage, error) {
	var req bodyRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return bodyPage{}, err
	}
	idx, metrics, err := s.pageIndex(ctx, secret, req.Cursor)
	if errors.Is(err, errPagedStale) {
		return bodyPage{Stale: true, Metrics: metrics}, nil
	}
	if err != nil {
		return bodyPage{}, err
	}
	page, err := idx.bodies(req.Regions)
	page.Metrics = metrics
	return page, err
}

type pageCall func(context.Context, string, any, any) error

type pageStats struct {
	ManifestPages, BodyPages, Records, BodyRecords, BodyBytes int
	Metrics                                                   SnapshotMetrics
}

func pagedGroups(ctx context.Context, call pageCall, local groups, localSummary summary, peer snapshotSummary) (groups, pageStats, error) {
	out := groups{}
	var stats pageStats
	for _, name := range slices.Sorted(maps.Keys(peer.Summary)) {
		hash := peer.Summary[name]
		if localSummary[name] == hash {
			out[name] = local[name]
			continue
		}
		idx, err := indexGroup(ctx, local[name])
		if err != nil {
			return nil, stats, err
		}
		cursor := pageCursor{peer.Version, name, hash}
		body, err := receivePagedGroup(ctx, call, idx, cursor, &stats)
		if err != nil {
			return nil, stats, err
		}
		out[name] = body
	}
	return out, stats, nil
}

func receivePagedGroup(ctx context.Context, call pageCall, local *recordIndex, cursor pageCursor, stats *pageStats) (json.RawMessage, error) {
	seen := map[entryID]bool{}
	assembled := group{Chats: map[string]exchange.History{}, Assets: map[string]int64{}}
	for after := 0; ; {
		var page manifestPage
		if err := call(ctx, "preview.manifest", manifestRequest{cursor, after}, &page); err != nil {
			return nil, err
		}
		stats.ManifestPages++
		stats.Metrics.add(page.Metrics)
		if page.Stale {
			return nil, errPagedStale
		}
		if len(page.Entries) > manifestPageRecords || page.Next != 0 && (len(page.Entries) == 0 || page.Next != after+len(page.Entries)) ||
			stats.Records+len(page.Entries) > maxRoundRecords {
			return nil, errors.New("无效的同步清单页面")
		}
		stats.Records += len(page.Entries)
		bodies := make([][]byte, len(page.Entries))
		missing := make([]int, 0)
		for position, entry := range page.Entries {
			if seen[entry.ID] || entry.Bytes <= 0 || entry.Bytes > maxRecordBytes || len(entry.Hash) != 64 {
				return nil, errors.New("同步清单记录无效或重复")
			}
			seen[entry.ID] = true
			if n, ok := local.byID[entry.ID]; ok && local.records[n].Hash == entry.Hash && local.records[n].Bytes == entry.Bytes {
				bodies[position] = local.records[n].body
				continue
			}
			if stats.BodyBytes+entry.Bytes > maxRoundBodyBytes {
				return nil, errors.New("同步预览正文超过单轮上限")
			}
			stats.BodyBytes += entry.Bytes
			stats.BodyRecords++
			missing = append(missing, position)
		}
		if err := readBodyPages(ctx, call, cursor, after, page.Entries, missing, bodies, stats); err != nil {
			return nil, err
		}
		for j, entry := range page.Entries {
			if len(bodies[j]) != entry.Bytes || digest(bodies[j]) != entry.Hash {
				return nil, errors.New("同步正文与清单摘要不符")
			}
			if err := putPagedEntry(&assembled, entry.ID, bodies[j]); err != nil {
				return nil, err
			}
		}
		if page.Next == 0 {
			break
		}
		after = page.Next
	}
	raw, err := json.Marshal(assembled)
	if err != nil {
		return nil, err
	}
	if digest(raw) != cursor.Hash {
		return nil, errors.New("同步分页重组结果与分组摘要不符")
	}
	return raw, nil
}

func readBodyPages(ctx context.Context, call pageCall, cursor pageCursor, after int, entries []manifestEntry, missing []int, bodies [][]byte, stats *pageStats) error {
	for j, offset := 0, 0; j < len(missing); {
		regions := make([]bodyRegion, 0, len(missing)-j)
		left := bodyPageBytes
		for j < len(missing) && left > 0 {
			index := missing[j]
			length := min(entries[index].Bytes-offset, left)
			regions = append(regions, bodyRegion{after + index, offset, length})
			left -= length
			offset += length
			if offset == entries[index].Bytes {
				j, offset = j+1, 0
			}
		}
		var page bodyPage
		if err := call(ctx, "preview.bodies", bodyRequest{cursor, regions}, &page); err != nil {
			return err
		}
		stats.BodyPages++
		stats.Metrics.add(page.Metrics)
		if page.Stale {
			return errPagedStale
		}
		if len(page.Chunks) != len(regions) {
			return errors.New("同步正文页面数量不符")
		}
		for i, region := range regions {
			index := region.Entry - after
			if len(page.Chunks[i]) != region.Bytes || len(bodies[index]) != region.Offset {
				return errors.New("同步正文页面范围不符")
			}
			bodies[index] = append(bodies[index], page.Chunks[i]...)
		}
	}
	return nil
}

func putPagedEntry(g *group, id entryID, raw []byte) error {
	switch id.Type {
	case "record":
		var r record
		if err := json.Unmarshal(raw, &r); err != nil {
			return err
		}
		if r.Key.Entity != id.Entity || r.Key.ID != id.ID {
			return errors.New("同步正文记录标识不符")
		}
		g.Records = append(g.Records, r)
	case "history":
		var h exchange.History
		if err := json.Unmarshal(raw, &h); err != nil {
			return err
		}
		if len(h.Messages) != 0 {
			return errors.New("会话摘要包含未分页消息")
		}
		g.Chats[id.ID] = h
	case "message":
		h, ok := g.Chats[id.ID]
		if !ok || id.Position != len(h.Messages) {
			return errors.New("同步消息顺序或历史不符")
		}
		var m exchange.Message
		if err := json.Unmarshal(raw, &m); err != nil {
			return err
		}
		h.Messages = append(h.Messages, m)
		g.Chats[id.ID] = h
	case "branch":
		var b branch
		if err := json.Unmarshal(raw, &b); err != nil {
			return err
		}
		if b.Fork.Session != id.ID || b.Fork.First != id.Fork {
			return errors.New("同步分支标识不符")
		}
		g.Branches = append(g.Branches, b)
	case "asset":
		var size int64
		if err := json.Unmarshal(raw, &size); err != nil {
			return err
		}
		g.Assets[id.ID] = size
	default:
		return fmt.Errorf("不支持的同步清单记录 %q", id.Type)
	}
	return nil
}
