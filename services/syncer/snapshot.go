package syncer

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"hreader/services/config"
	"hreader/services/database"
	"hreader/services/exchange"
	"hreader/services/network"
)

type legacySettingsKey struct{}

func withSettingsProtocol(ctx context.Context, ch *network.Channel) context.Context {
	if ch != nil && ch.WriteVersion() < network.ModelPreferencesWriteVersion {
		return context.WithValue(ctx, legacySettingsKey{}, true)
	}
	return ctx
}

type record struct {
	Key   exchange.Key
	Value exchange.Record
}

type branch struct {
	Fork   exchange.Fork
	Target string
}

type group struct {
	Records  []record
	Chats    map[string]exchange.History
	Branches []branch
	Assets   map[string]int64
}

type groups map[string]json.RawMessage
type summary map[string]string

type SnapshotMetrics struct {
	Snapshots   int
	CacheHits   int
	SnapshotMS  int64
	ReadMS      int64
	SerializeMS int64
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func groupName(key exchange.Key) string {
	id := key.ID
	switch key.Entity {
	case "settings":
		return "settings"
	case "chat_sessions":
		parts := strings.SplitN(id, ":", 3)
		if len(parts) == 3 {
			id = parts[1]
		}
	case "notes", "highlights", "annotations":
		id, _, _ = strings.Cut(id, ":")
	}
	if len(id) == 40 {
		if _, err := hex.DecodeString(id); err == nil {
			return "book:" + id
		}
	}
	return "library"
}

// Key comparisons only require equality. Use a connection-specific digest,
// leaving empty credentials distinguishable without sending any Key bytes.
func maskKey(r exchange.Record, secret []byte) exchange.Record {
	if r.Data != "" && r.Data != `""` {
		mac := hmac.New(sha256.New, secret)
		_, _ = mac.Write([]byte(r.Data))
		r.Data = `"` + hex.EncodeToString(mac.Sum(nil)) + `"`
	}
	return r
}

func pack(state exchange.State, sizes map[string]int64, secret []byte) (groups, error) {
	byName := map[string]*group{}
	get := func(name string) *group {
		if byName[name] == nil {
			byName[name] = &group{Chats: map[string]exchange.History{}, Assets: map[string]int64{}}
		}
		return byName[name]
	}
	for key, value := range state.Records {
		if key.Entity == "settings" && strings.HasPrefix(key.ID, "api:key:") {
			value = maskKey(value, secret)
		}
		g := get(groupName(key))
		g.Records = append(g.Records, record{key, value})
	}
	for id, history := range state.Chats {
		g := get(groupName(exchange.Key{Entity: "chat_sessions", ID: id}))
		g.Chats[id] = history
		for _, hash := range history.Assets {
			g.Assets[hash] = sizes[hash]
		}
	}
	for fork, target := range state.Branches {
		g := get(groupName(exchange.Key{Entity: "chat_sessions", ID: fork.Session}))
		g.Branches = append(g.Branches, branch{fork, target})
	}
	result := groups{}
	for name, g := range byName {
		slices.SortFunc(g.Records, func(a, b record) int {
			if n := strings.Compare(a.Key.Entity, b.Key.Entity); n != 0 {
				return n
			}
			return strings.Compare(a.Key.ID, b.Key.ID)
		})
		slices.SortFunc(g.Branches, func(a, b branch) int {
			if n := strings.Compare(a.Fork.Session, b.Fork.Session); n != 0 {
				return n
			}
			return strings.Compare(a.Fork.First, b.Fork.First)
		})
		b, err := json.Marshal(g)
		if err != nil {
			return nil, err
		}
		result[name] = b
	}
	return result, nil
}

func (g groups) summary() summary {
	out := make(summary, len(g))
	for name, body := range g {
		out[name] = digest(body)
	}
	return out
}

func (g groups) unpack() (exchange.State, map[string]int64, error) {
	state, sizes := exchange.NewState(), map[string]int64{}
	for name, body := range g {
		var item group
		if err := json.Unmarshal(body, &item); err != nil {
			return state, nil, err
		}
		for _, r := range item.Records {
			if _, exists := state.Records[r.Key]; exists || groupName(r.Key) != name {
				return state, nil, errors.New("同步记录重复或分组不符")
			}
			state.Records[r.Key] = r.Value
		}
		for id, h := range item.Chats {
			key := exchange.Key{Entity: "chat_sessions", ID: id}
			if groupName(key) != name || state.Records[key].Data == "" {
				return state, nil, errors.New("同步会话缺少对应记录")
			}
			state.Chats[id] = h
			for _, hash := range h.Assets {
				if _, ok := item.Assets[hash]; !ok {
					return state, nil, errors.New("同步会话缺少附件索引")
				}
			}
		}
		for _, b := range item.Branches {
			key := exchange.Key{Entity: "chat_sessions", ID: b.Fork.Session}
			if groupName(key) != name {
				return state, nil, errors.New("同步分支分组不符")
			}
			state.Branches[b.Fork] = b.Target
		}
		for hash, size := range item.Assets {
			decoded, err := hex.DecodeString(hash)
			prior, known := sizes[hash]
			if err != nil || len(decoded) != sha256.Size || size < 0 || size > 512<<20 || known && prior != size {
				return state, nil, errors.New("同步附件索引无效")
			}
			sizes[hash] = size
		}
	}
	return state, sizes, nil
}

func capture(ctx context.Context, secret []byte) (groups, error) {
	g, _, _, err := captureMeasured(ctx, secret)
	return g, err
}

func captureMeasured(ctx context.Context, secret []byte) (groups, map[string]int64, SnapshotMetrics, error) {
	var metrics SnapshotMetrics
	dir, err := os.MkdirTemp("", "hreader-sync-preview-*")
	if err != nil {
		return nil, nil, metrics, err
	}
	defer os.RemoveAll(dir)
	file, err := os.CreateTemp(dir, "snapshot-*.db")
	if err != nil {
		return nil, nil, metrics, err
	}
	path := file.Name()
	if err := file.Close(); err != nil {
		return nil, nil, metrics, err
	}
	started := time.Now()
	meta, err := database.SnapshotTo(ctx, path, nil, true, false)
	metrics.Snapshots = 1
	metrics.SnapshotMS = time.Since(started).Milliseconds()
	if err != nil {
		return nil, nil, metrics, err
	}
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	u := url.URL{Scheme: "file", Path: p, RawQuery: "mode=ro&immutable=1"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, nil, metrics, err
	}
	defer db.Close()
	started = time.Now()
	state, err := exchange.ReadSnapshot(ctx, db, meta.Files)
	metrics.ReadMS = time.Since(started).Milliseconds()
	if err != nil {
		return nil, nil, metrics, err
	}
	started = time.Now()
	// Filter before computing group digests and pages, including tombstones.
	if ctx.Value(legacySettingsKey{}) != nil {
		for k := range state.Records {
			if k.Entity == "settings" && strings.HasPrefix(k.ID, config.PreferencePrefix) {
				delete(state.Records, k)
			}
		}
	}
	g, err := pack(state, meta.Assets, secret)
	metrics.SerializeMS = time.Since(started).Milliseconds()
	return g, meta.Assets, metrics, err
}
