package exchange

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"hreader/services/config"
	"hreader/services/database"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func merge(t *testing.T, a, b State, opt Options) Plan {
	t.Helper()
	p, err := Merge(a, b, opt)
	must(t, err)
	return p
}
func put(s State, k Key, ms int64, data string) {
	op := "update"
	if data == "" {
		op = "delete"
	}
	s.Records[k] = Record{database.Change{ID: fmt.Sprint(ms), Device: "qa", ChangedMS: ms, Entity: k.Entity, Record: k.ID, Operation: op}, data}
}

const book = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const chat = "chat:" + book + ":s_1"
const inline = "inline:" + book + ":thread"

// Two independent profiles with unrelated device and message IDs.
func snapshot(t *testing.T, side string) State {
	t.Helper()
	root := t.TempDir()
	must(t, database.Open(root, true))
	defer database.Close()
	must(t, database.SaveProgress(book, "qa.pdf", 7))
	must(t, database.ChangeRecord(database.Notes, book, side, func([]byte) (any, error) { return map[string]string{"text": side}, nil }))
	messages := []any{map[string]string{"content": "common"}, map[string]any{"content": side, "attachments": []string{"data:image/png;base64,QUJD"}}}
	must(t, (database.Session{Book: book, ID: "s_1"}).Save(map[string]any{"session_id": "s_1", "messages": messages, "llm_state_json": fmt.Sprintf(`{"side":%q}`, side)}))
	must(t, (database.Session{Book: book, ID: "thread", Inline: true}).Save(map[string]any{"id": "thread", "messages": messages, "anchor": map[string]int{"pageNum": 1}}))
	for i := range 2 {
		must(t, database.ChangeRecord(database.Annotations, book, fmt.Sprintf("%s%d", side, i), func([]byte) (any, error) {
			return map[string]any{"sessionId": "s_1", "messageIndex": i}, nil
		}))
	}
	path := filepath.Join(root, "copy.db")
	must(t, os.WriteFile(path, nil, 0600))
	snap, err := database.SnapshotTo(t.Context(), path, nil, true, true)
	must(t, err)
	db, err := sql.Open("sqlite", path)
	must(t, err)
	defer db.Close()
	s, err := ReadSnapshot(t.Context(), db, snap.Files)
	must(t, err)
	return s
}

func TestIndependentSnapshotsAndReplay(t *testing.T) {
	a, b := snapshot(t, "a"), snapshot(t, "b")
	p := merge(t, a, b, Options{})
	if len(a.Chats) != 2 || len(b.Chats) != 2 || len(a.Branches) != 0 {
		t.Fatal("preview mutated inputs")
	}
	s := p.Result
	if len(s.Chats) != 3 || p.Branches != 1 || len(s.Ignored) != 1 || !reflect.DeepEqual(s.Chats[inline], a.Chats[inline]) || !reflect.DeepEqual(s.Chats[chat], a.Chats[chat]) {
		t.Fatal("original chat changed")
	}
	var branch string
	for _, v := range s.Branches {
		branch = v
	}
	h := s.Chats[branch]
	if len(h.Messages) != 2 || h.Messages[0].ID == a.Chats[chat].Messages[0].ID || h.State != b.Chats[chat].State || len(h.Assets) != 1 {
		t.Fatal("branch history", h)
	}
	for _, id := range []string{"a", "b"} {
		if s.Records[Key{"notes", book + ":" + id}].Data == "" {
			t.Fatal("lost independent note")
		}
	}
	for _, id := range []string{"a0", "b0", "a1", "b1"} {
		var pin link
		must(t, json.Unmarshal([]byte(s.Records[Key{"annotations", book + ":" + id}].Data), &pin))
		want := "s_1"
		if id == "b1" {
			want = sessionID(branch)
		}
		if pin.Session != want {
			t.Fatal("pin", id, pin.Session, want)
		}
	}
	for range 10 {
		next := merge(t, s, b, Options{})
		if len(next.Added)+len(next.Updated)+len(next.Deleted)+next.Branches != 0 || !reflect.DeepEqual(s, next.Result) {
			t.Fatal("replay", next.Added, next.Updated, next.Deleted)
		}
		s = next.Result
	}
	newer := b.Chats[chat]
	newer.Messages = append(newer.Messages, Message{ID: "extra", Data: `{"content":"more"}`})
	b.Chats[chat] = newer
	next := merge(t, s, b, Options{})
	if next.Branches != 0 || len(next.Result.Chats[branch].Messages) != 3 {
		t.Fatal("branch append")
	}
}

func TestReadingAndTombstones(t *testing.T) {
	a, b := NewState(), NewState()
	page := Key{"reading_progress", book}
	note := Key{"notes", book + ":n"}
	mark := Key{"highlights", book + ":h"}
	put(a, page, 1, `{"page":80}`)
	put(b, page, 2, `{"page":2}`)
	put(a, note, 3, "")
	put(b, note, 2, `{"text":"old"}`)
	put(a, mark, 2, "{}")
	put(b, mark, 3, "")
	p := merge(t, a, b, Options{})
	if p.Result.Records[page] != b.Records[page] || !p.Result.Records[note].deleted() || !p.Result.Records[mark].deleted() {
		t.Fatal(p)
	}
	if q := merge(t, a, b, Options{OnlyNew: true}); !reflect.DeepEqual(q.Result, a) {
		t.Fatal("only new touched existing data")
	}
	put(b, note, 4, `{"text":"valid"}`)
	if merge(t, a, b, Options{}).Result.Records[note] != b.Records[note] {
		t.Fatal("newer edit lost")
	}
}

func TestSameEndpointProfilesWithDifferentKeysRemainDistinct(t *testing.T) {
	local, remote := NewState(), NewState()
	localProfile := config.APIProfile{
		ID: "personal", Name: "Personal", Provider: "custom", BaseURL: "https://api.example/v1",
		Models: []string{"personal-model"},
	}
	remoteProfile := config.APIProfile{
		ID: "work", Name: "Work", Provider: "custom", BaseURL: "https://api.example/v1",
		Models: []string{"work-model"},
	}
	localProfileData, _ := json.Marshal(localProfile)
	remoteProfileData, _ := json.Marshal(remoteProfile)
	put(local, Key{"settings", "api:profile:personal"}, 1, string(localProfileData))
	put(local, Key{"settings", "api:key:personal"}, 1, `"personal-key"`)
	put(local, Key{"settings", "api:sidebar"}, 1, `{"profileId":"personal","model":"personal-model"}`)
	put(remote, Key{"settings", "api:profile:work"}, 2, string(remoteProfileData))
	put(remote, Key{"settings", "api:key:work"}, 2, `"work-key"`)
	put(remote, Key{"settings", "api:inline"}, 2, `{"profileId":"work","model":"work-model"}`)

	plan := merge(t, local, remote, Options{})
	for _, id := range []string{"personal", "work"} {
		if plan.Result.Records[Key{"settings", "api:profile:" + id}].deleted() {
			t.Fatalf("missing profile %q after merge", id)
		}
		if plan.Result.Records[Key{"settings", "api:key:" + id}].Data == "" {
			t.Fatalf("missing credential for profile %q after merge", id)
		}
	}
	var sidebar, inline config.APISelection
	if err := json.Unmarshal([]byte(plan.Result.Records[Key{"settings", "api:sidebar"}].Data), &sidebar); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(plan.Result.Records[Key{"settings", "api:inline"}].Data), &inline); err != nil {
		t.Fatal(err)
	}
	if sidebar.ProfileID != "personal" || inline.ProfileID != "work" {
		t.Fatalf("profile selections were aliased: sidebar=%+v inline=%+v", sidebar, inline)
	}
}

func TestRollbackAndDeletion(t *testing.T) {
	a, b := NewState(), NewState()
	session := Key{"chat_sessions", chat}
	put(a, session, 1, `{"session_id":"s_1"}`)
	put(b, session, 3, `{"session_id":"s_1"}`)
	short := History{Messages: []Message{{ID: "m", Data: "common"}}}
	long := History{Messages: []Message{{ID: "m", Data: "common"}, {ID: "tip", Data: "answer", Version: database.Change{ChangedMS: 2}}}}
	a.Chats[chat], b.Chats[chat] = short, long
	if len(merge(t, a, b, Options{}).Result.Chats[chat].Messages) != 2 {
		t.Fatal("append")
	}
	short.Rollbacks = []Rollback{{Cutoff: 1, Tip: "tip", Version: database.Change{ChangedMS: 4}}}
	a.Chats[chat] = short
	for _, p := range []Plan{merge(t, a, b, Options{}), merge(t, b, a, Options{})} {
		if len(p.Result.Chats[chat].Messages) != 1 {
			t.Fatal("rollback lost")
		}
	}
	long.Messages[1].Version.ChangedMS = 6
	if len(merge(t, a, b, Options{}).Result.Chats[chat].Messages) != 2 {
		t.Fatal("newer suffix ignored")
	}
	pin := Key{"annotations", book + ":p"}
	put(b, pin, 2, `{"sessionId":"s_1","messageIndex":1}`)
	put(a, session, 5, "")
	delete(a.Chats, chat)
	if len(merge(t, b, a, Options{}).Result.Chats) != 1 {
		t.Fatal("older deletion won")
	}
	put(a, session, 7, "")
	note := Key{"notes", book + ":n"}
	put(a, Key{"chat_sessions", inline}, 7, "")
	put(b, note, 2, `{"text":"kept","inlineConversationId":"thread"}`)
	p := merge(t, b, a, Options{})
	if len(p.Result.Chats) != 0 || !p.Result.Records[pin].deleted() || p.Result.Records[note].Data != `{"text":"kept"}` {
		t.Fatal("dependent links", p)
	}
}

func profile(s State, id, url, secret string, ms int64) {
	b, _ := json.Marshal(config.APIProfile{ID: id, Provider: "custom", BaseURL: url, Models: []string{"model"}})
	put(s, Key{"settings", "api:profile:" + id}, ms, string(b))
	put(s, Key{"settings", "api:key:" + id}, ms, fmt.Sprintf("%q", secret))
	put(s, Key{"settings", "api:sidebar"}, ms, fmt.Sprintf(`{"profileId":%q,"model":"model"}`, id))
}

func TestKeys(t *testing.T) {
	a, b := NewState(), NewState()
	profile(a, "a", "url", "local-secret", 1)
	profile(b, "b", "url", "remote-secret", 2)
	key := Key{"settings", "api:key:a"}
	p := merge(t, a, b, Options{})
	if len(p.Conflicts) != 0 {
		t.Fatal(p)
	}
	if !strings.Contains(p.Result.Records[key].Data, "local-secret") || !strings.Contains(p.Result.Records[Key{"settings", "api:key:b"}].Data, "remote-secret") {
		t.Fatal("same endpoint profiles were merged")
	}
	b = NewState()
	profile(b, "a", "other", "remote-secret", 3)
	p = merge(t, a, b, Options{})
	if len(p.Conflicts) != 1 || !reflect.DeepEqual(p.Result, a) {
		t.Fatal("changed endpoint reused credential")
	}
}

func TestRoundTripBranch(t *testing.T) {
	a, b := snapshot(t, "a"), snapshot(t, "b")
	a = merge(t, a, b, Options{}).Result
	for range 5 {
		b = merge(t, b, a, Options{}).Result
		a = merge(t, a, b, Options{}).Result
		for side, s := range map[string]State{"a": a, "b": b} {
			if len(s.Chats) != 3 || len(s.Branches) != 1 {
				t.Fatalf("%s has %d sessions, %d mappings", side, len(s.Chats), len(s.Branches))
			}
			for _, id := range []string{"a0", "b0", "a1", "b1"} {
				var pin link
				must(t, json.Unmarshal([]byte(s.Records[Key{"annotations", book + ":" + id}].Data), &pin))
				if (pin.Session == "s_1") != (id[1] == '0' || strings.HasPrefix(id, side)) {
					t.Fatal(side, id, pin.Session)
				}
			}
		}
	}
}

func TestModesAndLegacyAppend(t *testing.T) {
	a, b := NewState(), NewState()
	mode := Key{"settings", "preferences:pdfReadingMode"}
	put(a, mode, 5, `"disabled"`)
	put(b, mode, 6, `"allowed"`)
	k := Key{"chat_sessions", chat}
	put(a, k, 1, `{"session_id":"s_1"}`)
	put(b, k, 2, `{"session_id":"s_1"}`)
	a.Chats[chat] = History{Messages: []Message{{ID: "local-id", Data: "first"}}}
	b.Chats[chat] = History{Messages: []Message{{ID: "remote-id", Data: "first"}, {ID: "answer", Data: "response"}}, State: "new"}
	p := merge(t, a, b, Options{})
	h := p.Result.Chats[chat]
	if p.Result.Records[mode] != b.Records[mode] || h.Messages[0].ID != "local-id" || h.Messages[1].ID != "answer" || h.State != "new" || b.Chats[chat].Messages[0].ID != "remote-id" {
		t.Fatal("legacy append changed identity or inputs")
	}
	put(a, mode, 7, `"disabled"`)
	if merge(t, a, b, Options{}).Result.Records[mode] != a.Records[mode] {
		t.Fatal("older mode won")
	}
}

func TestOnlyNewSkipsDivergentPins(t *testing.T) {
	a, b := snapshot(t, "a"), snapshot(t, "b")
	p := merge(t, a, b, Options{OnlyNew: true})
	if _, ok := p.Result.Records[Key{"annotations", book + ":b1"}]; ok {
		t.Fatal("pin linked to unrelated local suffix")
	}
	if _, ok := p.Result.Records[Key{"annotations", book + ":b0"}]; !ok {
		t.Fatal("shared pin not imported")
	}
	if p.Branches != 0 || len(p.Updated)+len(p.Deleted) != 0 {
		t.Fatal("only new modified existing data")
	}
}

func TestSupplierSelectionAndChoices(t *testing.T) {
	a, b := NewState(), NewState()
	profile(a, "a", "url", "same-key", 1)
	profile(b, "b", "url", "same-key", 2)
	k := Key{"settings", "api:sidebar"}
	delete(a.Records, k)
	p := merge(t, a, b, Options{})
	if len(p.Conflicts) != 0 || p.Result.Records[k].Data != `{"profileId":"a","model":"model"}` {
		t.Fatal("unresolved alias", p.Result.Records[k])
	}
	profile(b, "b", "url", "different", 3)
	p = merge(t, a, b, Options{})
	if len(p.Conflicts) != 0 || len(p.Added) == 0 {
		t.Fatal("same endpoint profiles with different keys were not kept")
	}
	profile(b, "third", "another", "other-secret", 4)
	p = merge(t, NewState(), b, Options{})
	if len(p.Conflicts) != 0 || len(p.Added) != 5 {
		t.Fatal("new profiles", p.Added)
	}
}

func TestConfirmedConfigurationMatrix(t *testing.T) {
	const (
		k1         = "synthetic-key-one"
		k2         = "synthetic-key-two"
		k3         = "synthetic-key-three"
		url        = "https://example.invalid"
		changedURL = "https://replacement.invalid"
	)
	for _, tc := range []struct {
		name, localKey, otherKey, localURL, otherURL, wantKey, wantURL string
		localSame, otherSame, trusted, conflict                        bool
	}{
		{"unchanged", k1, k1, url, url, k1, url, true, true, true, false},
		{"local", k2, k1, url, url, k2, url, false, true, true, false},
		{"other", k1, k2, url, url, k2, url, true, false, true, false},
		{"same-concurrent", k2, k2, url, url, k2, url, false, false, true, false},
		{"different-concurrent", k2, k3, url, url, k2, url, false, false, true, true},
		{"untrusted", k1, k2, url, url, k1, url, false, false, false, true},
		{"other-interface", k1, k2, url, changedURL, k2, changedURL, true, false, true, false},
		{"local-interface", k2, k1, changedURL, url, k2, changedURL, false, true, true, false},
		{"both-interface", k2, k3, url, changedURL, k2, url, false, false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := NewState(), NewState()
			profile(a, "qa", tc.localURL, tc.localKey, 1)
			profile(b, "qa", tc.otherURL, tc.otherKey, 2)
			// Ordinary operations on either side of an unresolved setting still merge.
			first, last := Key{"notes", book + ":first"}, Key{"notes", book + ":last"}
			put(b, first, 0, `{"text":"before"}`)
			put(b, last, 3, `{"text":"after"}`)
			key := Key{"settings", "api:key:qa"}
			supplier := Key{"settings", "api:profile:qa"}
			opt := Options{}
			if tc.trusted {
				opt.LocalSettings = map[string]bool{key.ID: tc.localSame}
				opt.OtherSettings = map[string]bool{key.ID: tc.otherSame}
			}
			check := func(p Plan, wantKey, wantURL string) {
				t.Helper()
				var value string
				var cfg config.APIProfile
				must(t, json.Unmarshal([]byte(p.Result.Records[key].Data), &value))
				must(t, json.Unmarshal([]byte(p.Result.Records[supplier].Data), &cfg))
				if value != wantKey || cfg.BaseURL != wantURL || cfg.APIKey != "" ||
					p.Result.Records[first] != b.Records[first] || p.Result.Records[last] != b.Records[last] {
					t.Fatal("incorrect configuration or masked dependent changes")
				}
			}
			p := merge(t, a, b, opt)
			if (len(p.Conflicts) > 0) != tc.conflict {
				t.Fatal("conflict", p.Conflicts)
			}
			check(p, tc.wantKey, tc.wantURL)
			if tc.conflict {
				opt.Choices = map[string]Choice{"qa": Other}
				chosen := merge(t, a, b, opt)
				check(chosen, tc.otherKey, tc.otherURL)
				if !chosen.Derived[key] || len(chosen.Conflicts) != 0 {
					t.Fatal("choice did not create a resolved operation")
				}
			}
			raw, err := json.Marshal(p)
			must(t, err)
			if bytes.Contains(raw, []byte("synthetic-key")) {
				t.Fatal("plaintext Key in merge diagnostics")
			}
		})
	}
}

func TestConfirmedModelSelectionPreservesConcurrentLocalChange(t *testing.T) {
	a, b := NewState(), NewState()
	profile(a, "qa", "https://example.invalid", "synthetic-key", 1)
	profile(b, "qa", "https://example.invalid", "synthetic-key", 1)
	key := Key{"settings", "api:sidebar"}
	put(a, key, 2, `{"profileId":"","model":""}`)
	put(b, key, 3, `{"profileId":"qa","model":"model"}`)
	opt := Options{LocalSettings: map[string]bool{key.ID: false}, OtherSettings: map[string]bool{key.ID: false}}
	p := merge(t, a, b, opt)
	if p.Result.Records[key].Data != a.Records[key].Data {
		t.Fatal("concurrent cleared model was overridden")
	}
	// A later comparison of another setting must not swap the intentionally
	// different selections after both have acknowledged their own values.
	opt.LocalSettings[key.ID], opt.OtherSettings[key.ID] = true, true
	p = merge(t, a, b, opt)
	if p.Result.Records[key] != a.Records[key] {
		t.Fatal("unchanged concurrent selections were exchanged")
	}
	opt.OtherSettings[key.ID] = false

	p = merge(t, a, b, opt)
	if p.Result.Records[key].Data != b.Records[key].Data {
		t.Fatal("single-side model change did not propagate")
	}
}

func TestPendingCredentialDefersDependentModelChange(t *testing.T) {
	a, b := NewState(), NewState()
	profile(a, "qa", "https://example.invalid", "synthetic-local", 1)
	profile(b, "qa", "https://example.invalid", "synthetic-other", 2)
	selection := Key{"settings", "api:sidebar"}
	put(a, selection, 1, `{"profileId":"","model":""}`)
	opt := Options{LocalSettings: map[string]bool{selection.ID: true}}
	unresolved := merge(t, a, b, opt)
	if len(unresolved.Conflicts) != 1 || unresolved.Result.Records[selection] != a.Records[selection] {
		t.Fatal("pending credential applied a dependent model choice")
	}
	opt.Choices = map[string]Choice{"qa": Other}
	resolved := merge(t, a, b, opt)
	if len(resolved.Conflicts) != 0 || resolved.Result.Records[selection].Data != b.Records[selection].Data {
		t.Fatal("resolved credential did not release its dependent choice")
	}
}

func TestPreferenceAliasAndDeletion(t *testing.T) {
	local, peer := NewState(), NewState()
	profile(local, "a", "url", "shared", 1)
	profile(peer, "b", "url", "shared", 2)
	src := Key{"settings", config.PreferencePrefix + "inline/b/vendor/model"}
	dst := Key{"settings", config.PreferencePrefix + "inline/a/vendor/model"}
	put(peer, src, 3, `{"profileId":"b","model":"vendor/model","inputLimit":16000,"reasoningLevel":"low"}`)
	plan := merge(t, local, peer, Options{})
	got := plan.Result.Records[dst]
	var sel config.APISelection
	must(t, json.Unmarshal([]byte(got.Data), &sel))
	if !plan.Derived[dst] || got.Version.Record != dst.ID || sel.ProfileID != "a" || sel.Model != "vendor/model" || sel.InputLimit != 16000 || sel.ReasoningLevel != "low" {
		t.Fatalf("incorrect alias: %+v", got)
	}
	put(local, dst, 4, got.Data)
	if again := merge(t, local, peer, Options{}); again.Derived[dst] {
		t.Fatal("alias caused another write")
	}
	put(peer, src, 5, "")
	if merge(t, local, peer, Options{OnlyNew: true}).Result.Records[dst].deleted() {
		t.Fatal("only-new deleted local settings")
	}
	deletion := merge(t, local, peer, Options{})
	if !deletion.Result.Records[dst].deleted() {
		t.Fatal("newer deletion ignored")
	}
	const path = "data/providers.json"
	previous := config.APISettings{Preferences: map[string]config.APISelection{"inline/a/vendor/model": sel, "sidebar/a/vendor/model": sel}}
	data, err := json.Marshal(previous)
	must(t, err)
	files, err := SettingsFiles(deletion, map[string][]byte{path: data}, nil, false)
	must(t, err)
	var result config.APISettings
	must(t, json.Unmarshal(files[path], &result))
	if len(result.Preferences) != 1 || result.Preferences["sidebar/a/vendor/model"] != sel {
		t.Fatalf("unexpected preferences: %+v", result.Preferences)
	}
}
