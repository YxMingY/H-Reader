// Package syncer compares snapshots over an authenticated device connection.
package syncer

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"time"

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
	load func(context.Context, []byte) (groups, error)
}

func New() *Service { return &Service{load: capture} }

func (s *Service) Handle(ctx context.Context, secret []byte, method string, data json.RawMessage) (any, error) {
	switch method {
	case "summary":
		g, err := s.load(ctx, secret)
		if err != nil {
			return nil, errors.New("对方无法读取同步快照")
		}
		return g.summary(), nil
	case "compare":
		var req transfer
		if err := json.Unmarshal(data, &req); err != nil {
			return nil, errors.New("无效的同步请求")
		}
		g, err := s.load(ctx, secret)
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

func (s *Service) Preview(ctx context.Context, ch *network.Channel) (Preview, error) {
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	finish, err := ch.BeginComparison(ctx)
	if err != nil {
		return Preview{}, err
	}
	defer finish()
	secret := ch.KeyDigestSecret()
	for attempt := 0; attempt < 3; attempt++ {
		local, err := s.load(ctx, secret)
		if err != nil {
			return Preview{}, err
		}
		a := local.summary()
		var b summary
		if err = ch.Call(ctx, "summary", nil, &b); err != nil {
			return Preview{}, err
		}
		var res comparison
		if err = ch.Call(ctx, "compare", transfer{a, b, differences(local, b)}, &res); err != nil {
			return Preview{}, err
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
		fresh, err := s.current(ctx, ch, summaryID(a), summaryID(b))
		if err != nil {
			return Preview{}, err
		}
		if fresh {
			return Preview{d, res.Changes, summaryID(a), summaryID(b)}, nil
		}
	}
	return Preview{}, errors.New("两端数据仍在变化，请稍后重试")
}

func (s *Service) Current(ctx context.Context, ch *network.Channel, local, remote string) (bool, error) {
	finish, err := ch.BeginPreview()
	if err != nil {
		return false, err
	}
	defer finish()
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	return s.current(ctx, ch, local, remote)
}

func (s *Service) current(ctx context.Context, ch *network.Channel, local, remote string) (bool, error) {
	now, err := s.load(ctx, ch.KeyDigestSecret())
	if err != nil {
		return false, err
	}
	if summaryID(now.summary()) != local {
		return false, nil
	}
	var other summary
	if err := ch.Call(ctx, "summary", nil, &other); err != nil {
		return false, err
	}
	return summaryID(other) == remote, nil
}
