package backup

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"hreader/services/book"
	"hreader/services/config"
	"hreader/services/database"
)

// Exercise real SQLite snapshots and the archive importer, not just the
// in-memory merge. Both profiles continue independently from the same turn.
func TestTreeArchiveConvergesAcrossProfiles(t *testing.T) {
	root, paths := fixture(t)
	hash, err := book.CalculateFileHash(paths[0])
	must(t, err)
	session := database.Session{ID: "tree", Book: hash}
	profiles := []string{root, t.TempDir()}
	switchTo := func(i int) {
		t.Helper()
		must(t, database.Close())
		for _, key := range []string{"HOME", "APPDATA", "USERPROFILE", "XDG_CONFIG_HOME"} {
			t.Setenv(key, profiles[i])
		}
		_, err := config.LoadConfig()
		must(t, err)
	}
	save := func(child string) {
		t.Helper()
		rows := []any{map[string]any{"nodeId": "root", "role": "user", "content": "question", "readingPage": 5}, map[string]any{"nodeId": "root", "role": "assistant", "content": "answer"}}
		if child != "" {
			q := map[string]any{"role": "user", "parentId": "root", "nodeId": child, "content": child}
			if child == "local" {
				q["kind"] = "inline"
				q["quote"] = "answer"
			}
			rows = append(rows, q, map[string]any{"nodeId": child, "parentId": "root", "role": "assistant", "content": "reply"})
		} else {
			child = "root"
		}
		must(t, session.Save(map[string]any{"session_id": session.ID, "treeVersion": 1, "stateTip": child, "messages": rows, "message_count": len(rows)}))
	}
	export := func(name string) string {
		path := filepath.Join(root, name+".hreader")
		must(t, Export(t.Context(), path, Options{Paths: paths[:1]}, nil))
		var m Manifest
		must(t, json.Unmarshal(unpack(t, path)["manifest.json"], &m))
		if m.Schema != 2 {
			t.Fatal("archive readable by linear-only client")
		}
		return path
	}
	apply := func(path string) {
		t.Helper()
		job, _ := preview(t, path, "merge")
		_, err := job.Commit(t.Context(), nil, false)
		must(t, err)
	}
	check := func() {
		t.Helper()
		var doc struct {
			TreeVersion int
			Messages    []struct {
				NodeID, ParentID, Quote, Role string
				ReadingPage                   int
			}
		}
		must(t, session.Load(&doc))
		if len(doc.Messages) != 6 || doc.TreeVersion != 1 {
			t.Fatalf("lost or repeated rows: %+v", doc)
		}
		ids := map[string]int{}
		for _, m := range doc.Messages {
			ids[m.NodeID]++
			if m.NodeID != "root" && m.ParentID != "root" || m.NodeID == "root" && m.Role == "user" && m.ReadingPage != 5 || m.NodeID == "local" && m.Role == "user" && m.Quote != "answer" {
				t.Fatal(m)
			}
		}
		if ids["root"] != 2 || ids["local"] != 2 || ids["remote"] != 2 {
			t.Fatal(ids)
		}
	}
	save("")
	first := export("first-tree")
	save("local")
	switchTo(1)
	apply(first)
	save("remote")
	remote := export("remote-tree")
	switchTo(0)
	apply(remote)
	check()
	_, p := preview(t, remote, "merge")
	if p.Updated+p.Added+p.Branches+p.Deleted != 0 {
		t.Fatalf("replay changed tree: %+v", p)
	}
	combined := export("combined")
	switchTo(1)
	apply(combined)
	check()
}
