package syncer

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"hreader/services/database"
	"hreader/services/exchange"
)

func TestPagedPreviewSkipsSharedChatBodies(t *testing.T) {
	ctx := t.Context()
	book := strings.Repeat("a", 40)
	session := "chat:" + book + ":shared"
	state := exchange.NewState()
	for i := range 260 {
		id := fmt.Sprintf("%s:note-%03d", book, i)
		state.Records[exchange.Key{Entity: "notes", ID: id}] = exchange.Record{
			Version: database.Change{ID: id, Device: "synthetic-local", Operation: "insert", ChangedMS: 12},
			Data:    `{"text":"synthetic note"}`,
		}
	}
	state.Records[exchange.Key{Entity: "chat_sessions", ID: session}] = exchange.Record{Data: `{"title":"Shared synthetic chat"}`}
	history := exchange.History{}
	for i := range 5 {
		id := fmt.Sprintf("synthetic-message-%d", i)
		history.Messages = append(history.Messages, exchange.Message{ID: id, Data: `{"text":"` + strings.Repeat("a", 180<<10) + `"}`})
	}
	state.Chats[session] = history
	state.Records[exchange.Key{Entity: "books", ID: strings.Repeat("b", 40)}] = exchange.Record{Data: `{}`}
	local, err := pack(state, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	key := exchange.Key{Entity: "notes", ID: book + ":note-128"}
	for _, size := range []int{25, bodyPageBytes*2 + 5} {
		t.Run(fmt.Sprintf("note-%d-bytes", size), func(t *testing.T) {
			next := state.Records[key]
			next.Version.ChangedMS++
			next.Data = `{"text":"` + strings.Repeat("b", size) + `"}`
			state.Records[key] = next
			peer, err := pack(state, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			peerSummary := snapshotSummary{Summary: peer.summary(), Version: "synthetic-stable-version"}
			peerIndex, err := indexGroup(ctx, peer["book:"+book])
			if err != nil {
				t.Fatal(err)
			}
			var sent, received int
			call := func(_ context.Context, method string, input, output any) error {
				request, err := json.Marshal(input)
				if err != nil {
					return err
				}
				sent += len(request)
				var response any
				switch method {
				case "preview.manifest":
					req := input.(manifestRequest)
					if req.Cursor.Group != "book:"+book {
						t.Fatal("equal group was paginated", req.Cursor.Group)
					}
					response, err = peerIndex.manifest(req.After)
				case "preview.bodies":
					req := input.(bodyRequest)
					for _, region := range req.Regions {
						if got := peerIndex.records[region.Entry].ID; got.Type != "record" || got.ID != key.ID {
							t.Fatal("unrelated body requested", got)
						}
					}
					response, err = peerIndex.bodies(req.Regions)
				default:
					t.Fatal("unexpected RPC", method)
				}
				if err != nil {
					return err
				}
				wire, err := json.Marshal(response)
				if err != nil {
					return err
				}
				received += len(wire)
				return json.Unmarshal(wire, output)
			}
			start := time.Now()
			assembled, stats, err := pagedGroups(ctx, call, local, local.summary(), peerSummary)
			elapsed := time.Since(start)
			if err != nil || !maps.EqualFunc(assembled, peer, func(a, b json.RawMessage) bool { return string(a) == string(b) }) {
				t.Fatalf("group reconstruction failed: %v, %+v", err, stats)
			}
			if stats.ManifestPages < 3 || stats.BodyRecords != 1 || stats.BodyPages != (stats.BodyBytes+bodyPageBytes-1)/bodyPageBytes {
				t.Fatalf("unexpected page count: %+v", stats)
			}
			paged, err := compare(local, assembled)
			if err != nil {
				t.Fatal(err)
			}
			old, err := compare(local, peer)
			if err != nil || !reflect.DeepEqual(old, paged) {
				t.Fatal(old, paged, err)
			}
			oldRequest, _ := json.Marshal(transfer{local.summary(), peer.summary(), differences(local, peer.summary())})
			oldResponse, _ := json.Marshal(comparison{Groups: differences(peer, local.summary())})
			t.Logf("paged requests=%d bytes responses=%d bytes manifest=%d body=%d bodyRecords=%d elapsed=%s; V2 comparison requests=%d bytes responses=%d bytes",
				sent, received, stats.ManifestPages, stats.BodyPages, stats.BodyRecords, elapsed, len(oldRequest), len(oldResponse))
		})
	}
}

func TestPagedPreviewCursorExpiresOnBusinessAndConfigChange(t *testing.T) {
	root := t.TempDir()
	if err := database.Open(root, true); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	ctx, s, secret := t.Context(), New(), []byte("synthetic-connection")
	book := strings.Repeat("a", 40)
	put := func(text string) error {
		return database.ChangeRecord(database.Notes, book, "one-note", func([]byte) (any, error) {
			if text == "" {
				return nil, nil
			}
			return map[string]string{"text": text}, nil
		})
	}
	if err := put("before"); err != nil {
		t.Fatal(err)
	}
	cursor := func() pageCursor {
		t.Helper()
		g, v, m, err := s.snapshot(ctx, secret)
		if err != nil || m.Snapshots != 1 {
			t.Fatal(v, m, err)
		}
		return pageCursor{v, "book:" + book, g.summary()["book:"+book]}
	}
	request := func(cursor pageCursor, after int) manifestPage {
		t.Helper()
		raw, err := json.Marshal(manifestRequest{cursor, after})
		if err != nil {
			t.Fatal(err)
		}
		page, err := s.serveManifest(ctx, secret, raw)
		if err != nil {
			t.Fatal(err)
		}
		return page
	}
	for _, item := range []struct {
		name   string
		change func() error
	}{
		{"edit", func() error { return put("after") }},
		{"delete", func() error { return put("") }},
		{"providers-file", func() error {
			return os.WriteFile(filepath.Join(root, "data", "providers.json"), []byte(`{"profiles":[]}`), 0600)
		}},
	} {
		t.Run(item.name, func(t *testing.T) {
			before := cursor()
			first := request(before, 0)
			if first.Stale || first.Metrics.Snapshots != 0 || len(first.Entries) == 0 {
				t.Fatal(first)
			}
			if err := item.change(); err != nil {
				t.Fatal(err)
			}
			if replay := request(before, 1); !replay.Stale || replay.Metrics.Snapshots != 0 {
				t.Fatal("retired cursor reused or rebuilt", replay)
			}
			for range 3 {
				value, err := s.Handle(ctx, secret, "version", nil)
				if err != nil || value.(database.Version).String() == before.Version {
					t.Fatal(value, err)
				}
			}
			s.mu.Lock()
			caches := len(s.caches)
			s.mu.Unlock()
			t.Logf("stale check: %s accepted 0 retired pages, retained %d snapshots and built 0", item.name, caches)
		})
	}
}
