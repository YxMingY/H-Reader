package syncer

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"hreader/services/backup"
	"hreader/services/config"
	"hreader/services/database"
	"hreader/services/exchange"
	"hreader/services/network"
)

const peerTestBook = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

type fixtureClocks struct {
	Version   database.Version
	Sources   map[string]database.SyncCursor
	Relations int
}

type fixturePairing struct {
	ID, Token string
}

type fixtureStatus struct {
	Port    int             `json:"port"`
	Pending *fixturePairing `json:"pending"`
	Online  map[string]bool `json:"online"`
}

type fixtureRequest struct {
	Action, ID, Token string
	Port              int
	Local, Peer       fixtureClocks
	Choices           map[string]exchange.Choice
}

type fixtureResponse struct {
	Error             string
	Status            fixtureStatus
	Clocks            fixtureClocks
	Preview           Preview
	LocalPlanSize     int
	AttachmentBytes   int64
	CredentialMatches bool
}

func TestSyncPreviewFixtureDevice(t *testing.T) {
	root := os.Getenv("HREADER_SYNC_FIXTURE_ROOT")
	if root == "" {
		return
	}
	if err := database.Open(root, false); err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	svc := New()
	identityPath := filepath.Join(root, "identity.json")
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	identity, err := json.Marshal(map[string]any{"Key": key, "Name": "QA fixture reader", "Port": 0, "Peers": map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(identityPath, identity, 0600); err != nil {
		t.Fatal(err)
	}
	handler := svc.Handle
	if signal := os.Getenv("HREADER_SYNC_QA_VERSION_PAUSE"); signal != "" {
		handler = func(ctx context.Context, secret []byte, method string, raw json.RawMessage) (any, error) {
			if method == "version" {
				f, openErr := os.OpenFile(signal, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
				if openErr == nil {
					if err := f.Close(); err != nil {
						return nil, err
					}
					if err := waitFixtureFile(ctx, signal+".written"); err != nil {
						return nil, err
					}
				} else if !os.IsExist(openErr) {
					return nil, openErr
				}
			}
			return svc.Handle(ctx, secret, method, raw)
		}
	}
	manager, err := network.Start(identityPath, handler, database.RevokeSyncPeer)
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	db, err := sql.Open("sqlite", filepath.Join(root, "data", "hreader.db")+"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	scanner, enc := bufio.NewScanner(os.Stdin), json.NewEncoder(os.Stdout)
	for scanner.Scan() {
		var req fixtureRequest
		var res fixtureResponse
		err = json.Unmarshal(scanner.Bytes(), &req)
		if err == nil {
			err = handlePreviewFixture(t.Context(), manager, svc, db, req, &res)
		}
		if err != nil {
			res.Error = err.Error()
		}
		if err := enc.Encode(res); err != nil {
			t.Fatal(err)
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
}

func handlePreviewFixture(ctx context.Context, manager *network.Manager, svc *Service, db *sql.DB, req fixtureRequest, res *fixtureResponse) error {
	switch req.Action {
	case "status":
		return json.Unmarshal([]byte(manager.Status()), &res.Status)
	case "connect":
		return manager.ConnectManual("127.0.0.1", req.Port)
	case "decide":
		return manager.Decide(req.Token, true)
	case "preview":
		ch, err := manager.PreviewChannel(req.ID)
		if err != nil {
			return err
		}
		res.Preview, err = svc.Preview(ctx, ch)
		return err
	case "prepare", "prepare-material", "stale-before-commit":
		ch, err := manager.PreviewChannel(req.ID)
		if err != nil {
			return err
		}
		release, err := ch.BeginComparison(ctx)
		if err != nil {
			return err
		}
		defer release()
		p, err := svc.prepareWrite(ctx, ch, req.Token, req.Choices)
		if err != nil {
			return err
		}
		res.LocalPlanSize = len(p.plan.Added) + len(p.plan.Updated) + len(p.plan.Deleted)
		if req.Action == "prepare-material" {
			material, err := collectWriteMaterial(ctx, p)
			if err != nil {
				return err
			}
			res.AttachmentBytes = material.Bytes
			if data := material.Files[providersFile]; len(data) > 0 {
				var settings config.APISettings
				if err := json.Unmarshal(data, &settings); err != nil {
					return err
				}
				res.CredentialMatches = len(settings.Profiles) == 1 && settings.Profiles[0].APIKey == "qa-key-other"
			}
		}
		if req.Action == "stale-before-commit" {
			if err := database.ChangeRecord(database.Notes, peerTestBook, "committed-after-prepare", func([]byte) (any, error) {
				return map[string]string{"text": "write between prepare and commit"}, nil
			}); err != nil {
				return err
			}
			return database.CommitSyncPlan(ctx, p.offer.SourceVersion, func(*sql.Tx) error {
				return errors.New("stale batch reached the writer")
			})
		}
		return nil
	case "clock":
		version, err := database.CurrentVersion(ctx)
		if err != nil {
			return err
		}
		res.Clocks = fixtureClocks{Version: version, Sources: map[string]database.SyncCursor{}}
		rows, err := db.Query(`SELECT device_id, origin_seq, change_id FROM change_log c
			WHERE origin_seq=(SELECT max(origin_seq) FROM change_log WHERE device_id=c.device_id)`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id string
			var c database.SyncCursor
			if err = rows.Scan(&id, &c.Continuous, &c.Tip); err != nil {
				rows.Close()
				return err
			}
			res.Clocks.Sources[id] = c
		}
		if err = rows.Err(); err != nil {
			rows.Close()
			return err
		}
		if err = rows.Close(); err != nil {
			return err
		}
		return db.QueryRow("SELECT count(*) FROM sync_cursors").Scan(&res.Clocks.Relations)
	case "seed":
		// The identity fingerprint is supplied by the authenticated peer as its
		// own pending ID. Keep test-only cursor writes in the subprocess.
		return seedPreviewFixture(db, req)
	case "clear":
		_, err := db.Exec("DELETE FROM sync_relationships")
		return err
	case "uncache":
		svc.InvalidateAll()
		return nil
	case "save-api":
		profile := config.APIProfile{ID: "qa", Provider: "openai", BaseURL: "https://example.test/v1", APIKey: req.Token}
		data, err := json.Marshal(config.APISettings{Version: 2, Profiles: []config.APIProfile{profile}})
		if err != nil {
			return err
		}
		profile.APIKey = ""
		return database.TrackSettings("api", map[string]any{
			"profile:qa": profile, "key:qa": req.Token, "sidebar": config.APISelection{}, "inline": config.APISelection{},
		}, func() error {
			path := filepath.Join(os.Getenv("HREADER_SYNC_FIXTURE_ROOT"), "data", "providers.json")
			return os.WriteFile(path, data, 0600)
		})
	case "damage-image":
		hash := fmt.Sprintf("%x", sha256.Sum256([]byte{0xff, 0xd8, 0xff, 0xd9}))
		dir := filepath.Join(os.Getenv("HREADER_SYNC_FIXTURE_ROOT"), "data")
		return os.WriteFile(assetPath(dir, hash), []byte("damaged"), 0600)
	case "reuse":
		for _, id := range []string{"reuse-one", "reuse-two"} {
			if err := saveFixtureImage(peerTestBook, id); err != nil {
				return err
			}
		}
		return nil
	case "arm-version-write":
		go func() {
			if err := waitFixtureFile(ctx, req.Token); err != nil {
				return
			}
			err := database.ChangeRecord(database.Notes, peerTestBook, "late-note", func([]byte) (any, error) {
				return map[string]string{"text": "note committed while the peer checks its version"}, nil
			})
			if err == nil {
				_ = os.WriteFile(req.Token+".written", nil, 0600)
			}
		}()
		return nil
	case "edit":
		return database.ChangeRecord(database.Notes, peerTestBook, "test-updated-note", func([]byte) (any, error) {
			return map[string]string{"text": "a second synthetic note"}, nil
		})
	default:
		return fmt.Errorf("unknown fixture command %q", req.Action)
	}
}

func seedPreviewFixture(db *sql.DB, req fixtureRequest) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`INSERT INTO sync_relationships VALUES(?,?,?,?,?,?,?,?,?,?)`, req.Token, req.ID, database.FullSyncScope, "synthetic-shared-confirmation",
		req.Local.Version.Epoch, req.Peer.Version.Epoch, req.Local.Version.Sequence, req.Peer.Version.Sequence, req.Local.Version.Config, req.Peer.Version.Config); err != nil {
		return err
	}
	for origin, cursor := range req.Local.Sources {
		for _, direction := range []string{"received", "acknowledged"} {
			if _, err = tx.Exec(`INSERT INTO sync_cursors VALUES(?,?,?,?,?,?,'[]')`, req.Token, req.ID, direction, origin, cursor.Continuous, cursor.Tip); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func waitFixtureFile(ctx context.Context, path string) error {
	ctx, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	tick := time.NewTicker(4 * time.Millisecond)
	defer tick.Stop()
	for {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}

type fixtureDevice struct {
	stdin io.WriteCloser
	out   *bufio.Reader
}

func startPreviewFixture(t *testing.T, ctx context.Context, root string, env ...string) fixtureDevice {
	t.Helper()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSyncPreviewFixtureDevice$")
	cmd.Env = append(append(os.Environ(), "HREADER_SYNC_FIXTURE_ROOT="+root), env...)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = in.Close()
		if err := cmd.Wait(); err != nil && ctx.Err() == nil {
			t.Error(err)
		}
	})
	return fixtureDevice{stdin: in, out: bufio.NewReader(out)}
}

func (d fixtureDevice) ask(t *testing.T, action fixtureRequest) fixtureResponse {
	t.Helper()
	result := d.try(t, action)
	if result.Error != "" {
		t.Fatalf("fixture %s: %s", action.Action, result.Error)
	}
	return result
}

func (d fixtureDevice) try(t *testing.T, action fixtureRequest) fixtureResponse {
	t.Helper()
	if err := json.NewEncoder(d.stdin).Encode(action); err != nil {
		t.Fatal(err)
	}
	line, err := d.out.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	var res fixtureResponse
	if err = json.Unmarshal(line, &res); err != nil {
		t.Fatalf("fixture %s: %s (decode: %v)", action.Action, res.Error, err)
	}
	return res
}

func saveFixtureImage(book, id string) error {
	return (database.Session{Book: book, ID: id}).Save(map[string]any{
		"session_id": id, "messages": []any{map[string]any{"role": "user", "content": "QA", "attachments": []string{"data:image/jpeg;base64,/9j/2Q=="}}},
	})
}

func makePreviewFixtureProfiles(t *testing.T, sharedImage bool) (string, string) {
	t.Helper()
	a, b := t.TempDir(), t.TempDir()
	if err := database.Open(a, true); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	if err := database.ChangeRecord(database.Notes, peerTestBook, "shared-note", func([]byte) (any, error) {
		return map[string]string{"text": "common synthetic note"}, nil
	}); err != nil {
		t.Fatal(err)
	}
	for i := range 40 {
		if err := database.ChangeRecord(database.Notes, fmt.Sprintf("%040x", i+1), "unrelated", func([]byte) (any, error) {
			return map[string]string{"text": "unchanged synthetic note in an unrelated book"}, nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	messages := make([]map[string]string, 5)
	for i := range messages {
		messages[i] = map[string]string{"role": "user", "content": strings.Repeat("test ", 36<<10)}
	}
	if err := (database.Session{Book: peerTestBook, ID: "shared-session"}).Save(map[string]any{"session_id": "shared-session", "messages": messages}); err != nil {
		t.Fatal(err)
	}
	if sharedImage {
		if err := saveFixtureImage(fmt.Sprintf("%040x", 1), "source"); err != nil {
			t.Fatal(err)
		}
	}
	archive := filepath.Join(t.TempDir(), "comparison-fixture.hreader")
	if err := backup.Export(t.Context(), archive, backup.Options{Full: true}, nil); err != nil {
		t.Fatal(err)
	}
	if err := database.Open(b, true); err != nil {
		t.Fatal(err)
	}
	imp, err := backup.Prepare(t.Context(), archive)
	if err != nil {
		t.Fatal(err)
	}
	defer imp.Close()
	if _, err := imp.Preview(t.Context(), "merge"); err != nil {
		t.Fatal(err)
	}
	if _, err := imp.Commit(t.Context(), nil, false); err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	return a, b
}

func pairedPreviewFixtures(t *testing.T, sharedImage bool, peerEnv ...string) (a, b fixtureDevice, peerA, peerB string, seed func()) {
	t.Helper()
	aRoot, bRoot := makePreviewFixtureProfiles(t, sharedImage)
	ctx, stop := context.WithTimeout(t.Context(), 40*time.Second)
	t.Cleanup(stop)
	a, b = startPreviewFixture(t, ctx, aRoot), startPreviewFixture(t, ctx, bRoot, peerEnv...)
	port := b.ask(t, fixtureRequest{Action: "status"}).Status.Port
	a.ask(t, fixtureRequest{Action: "connect", Port: port})
	waitStatus := func(d fixtureDevice, match func(fixtureStatus) bool) fixtureStatus {
		t.Helper()
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		for {
			status := d.ask(t, fixtureRequest{Action: "status"}).Status
			if match(status) {
				return status
			}
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-tick.C:
			}
		}
	}
	pending := func(s fixtureStatus) bool { return s.Pending != nil }
	onA, onB := waitStatus(a, pending).Pending, waitStatus(b, pending).Pending
	a.ask(t, fixtureRequest{Action: "decide", Token: onA.Token})
	b.ask(t, fixtureRequest{Action: "decide", Token: onB.Token})
	waitStatus(a, func(s fixtureStatus) bool { return s.Online[onA.ID] })
	waitStatus(b, func(s fixtureStatus) bool { return s.Online[onB.ID] })
	ac := a.ask(t, fixtureRequest{Action: "clock"}).Clocks
	bc := b.ask(t, fixtureRequest{Action: "clock"}).Clocks
	if len(ac.Sources) == 0 || !reflect.DeepEqual(ac.Sources, bc.Sources) {
		t.Fatal("backup did not preserve the same source checkpoints")
	}
	seed = func() {
		a.ask(t, fixtureRequest{Action: "seed", Token: onB.ID, ID: onA.ID, Local: ac, Peer: bc})
		b.ask(t, fixtureRequest{Action: "seed", Token: onA.ID, ID: onB.ID, Local: bc, Peer: ac})
	}
	return a, b, onA.ID, onB.ID, seed
}

func TestPreviewTwoProcessesWithConfirmedAndMissingBaseline(t *testing.T) {
	a, b, peer, _, seed := pairedPreviewFixtures(t, false)
	seed()
	empty := a.ask(t, fixtureRequest{Action: "preview", ID: peer}).Preview.Diagnostics
	if empty.Mode != "增量核对" || empty.BodyRecords != 0 || empty.ManifestPages != 0 || empty.LocalMetrics.Snapshots != 0 || empty.RemoteMetrics.Snapshots != 0 {
		t.Fatalf("invalid empty incremental round: %+v", empty)
	}
	a.ask(t, fixtureRequest{Action: "clear"})
	b.ask(t, fixtureRequest{Action: "clear"})
	b.ask(t, fixtureRequest{Action: "edit"})
	full := a.ask(t, fixtureRequest{Action: "preview", ID: peer}).Preview
	if full.Diagnostics.Mode != "分页核对" || full.Diagnostics.BodyRecords != 1 || full.Local.ByType["notes"].Added != 1 {
		t.Fatalf("unexpected full comparison: %+v", full)
	}
	seed()
	a.ask(t, fixtureRequest{Action: "uncache"})
	b.ask(t, fixtureRequest{Action: "uncache"})
	aBefore := a.ask(t, fixtureRequest{Action: "clock"}).Clocks
	bBefore := b.ask(t, fixtureRequest{Action: "clock"}).Clocks
	delta := a.ask(t, fixtureRequest{Action: "preview", ID: peer}).Preview
	if delta.Diagnostics.Mode != "增量核对" || delta.Diagnostics.BodyRecords != 1 ||
		delta.Local.ByType["notes"] != full.Local.ByType["notes"] || len(delta.Local.KeyConflicts) != len(full.Local.KeyConflicts) {
		t.Fatalf("unexpected delta: %+v", delta)
	}
	if !reflect.DeepEqual(aBefore, a.ask(t, fixtureRequest{Action: "clock"}).Clocks) ||
		!reflect.DeepEqual(bBefore, b.ask(t, fixtureRequest{Action: "clock"}).Clocks) {
		t.Fatal("preview advanced stored positions or changed the business versions")
	}
	for _, d := range []Diagnostics{empty, full.Diagnostics, delta.Diagnostics} {
		t.Logf("%s sent=%d received=%d peerSent=%d peerReceived=%d manifest=%d bodies=%d/%d snapshots=%d/%d elapsed=%dms reason=%q",
			d.Mode, d.SentBytes, d.ReceivedBytes, d.PeerSentBytes, d.PeerReceivedBytes, d.ManifestPages, d.BodyPages, d.BodyRecords, d.LocalMetrics.Snapshots, d.RemoteMetrics.Snapshots, d.ElapsedMS, d.Fallback)
	}
}

func TestPreviewAttachmentDedupAcrossBooks(t *testing.T) {
	for _, tc := range []struct {
		name   string
		shared bool
		want   int64
	}{
		{"already-in-another-book", true, 0}, {"missing-twice", false, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b, fromA, fromB, seed := pairedPreviewFixtures(t, tc.shared)
			seed()
			b.ask(t, fixtureRequest{Action: "reuse"})
			check := func(mode string) {
				for i, side := range []struct {
					device fixtureDevice
					peer   string
				}{{a, fromA}, {b, fromB}} {
					p := side.device.ask(t, fixtureRequest{Action: "preview", ID: side.peer}).Preview
					receive, send := p.Local, p.Remote
					if i == 1 {
						receive, send = send, receive
					}
					t.Logf("initiator=%d mode=%s bytes=%d/%d reason=%s", i, p.Diagnostics.Mode, receive.AttachmentBytes, send.AttachmentBytes, p.Diagnostics.Fallback)
					if p.Diagnostics.Mode != mode || receive.ByType["chat_sessions"].Added != 2 || receive.AttachmentBytes != tc.want || send.AttachmentBytes != 0 {
						t.Errorf("expected %s with two sessions and %d missing bytes, got %+v", mode, tc.want, receive)
					}
				}
			}
			// A brand-new asset has no book route in the log, so the planner
			// conservatively falls back to full paging for that case.
			if tc.shared {
				check("增量核对")
			} else {
				check("分页核对")
			}
			a.ask(t, fixtureRequest{Action: "clear"})
			b.ask(t, fixtureRequest{Action: "clear"})
			check("分页核对")
		})
	}
}

func TestAssetPresencePagesAndExpiry(t *testing.T) {
	svc := New()
	secret := []byte("fixture connection")
	const version = "fixture-version"
	have, candidates := map[string]int64{}, map[string]int64{}
	for i := 0; i < manifestPageRecords+1; i++ {
		hash := fmt.Sprintf("%064x", i)
		candidates[hash] = 4
		if i%2 == 0 {
			have[hash] = 4
		}
	}
	svc.caches[digest(secret)+":"+version] = cachedSnapshot{created: time.Now(), assets: have}
	pages := 0
	count := countSnapshotAssets(t.Context(), version, func(q assetQuery) (assetReply, error) {
		pages++
		return svc.assetPresence(secret, q)
	})
	if n, err := count(nil); err != nil || n != 0 || pages != 0 {
		t.Fatal(n, err, pages)
	}
	if n, err := count(candidates); err != nil || n != 4*(manifestPageRecords/2) || pages != 2 {
		t.Fatal(n, err, pages)
	}
	if _, err := svc.assetPresence(secret, assetQuery{version, []string{"invalid"}}); err == nil {
		t.Fatal("invalid hash accepted")
	}
	if _, err := svc.assetPresence(secret, assetQuery{version, make([]string, manifestPageRecords+1)}); err == nil {
		t.Fatal("oversize query accepted")
	}
	other, err := svc.assetPresence([]byte("different connection"), assetQuery{version, []string{strings.Repeat("0", 64)}})
	if err != nil || !other.Stale {
		t.Fatal("asset index crossed connections")
	}
	svc.InvalidateAll()
	if _, err := count(candidates); !errors.Is(err, errPagedStale) {
		t.Fatal("evicted snapshot treated as empty", err)
	}
}

func TestPreviewRetriesIfLocalWriteLandsDuringFinalRemoteCheck(t *testing.T) {
	for _, mode := range []string{"first", "incremental", "empty incremental"} {
		t.Run(mode, func(t *testing.T) {
			signal := filepath.Join(t.TempDir(), "checking")
			a, b, peer, _, seed := pairedPreviewFixtures(t, false, "HREADER_SYNC_QA_VERSION_PAUSE="+signal)
			if mode != "first" {
				seed()
			}
			if mode != "empty incremental" {
				b.ask(t, fixtureRequest{Action: "edit"})
			}
			a.ask(t, fixtureRequest{Action: "arm-version-write", Token: signal})
			preview := a.ask(t, fixtureRequest{Action: "preview", ID: peer}).Preview
			if preview.Diagnostics.Attempts != 2 || preview.Remote.ByType["notes"].Added != 1 {
				t.Fatalf("preview returned the pre-check version: %+v", preview)
			}
		})
	}
}

func TestWritePlanTwoAuthenticatedProcesses(t *testing.T) {
	a, b, peerA, peerB, _ := pairedPreviewFixtures(t, false)
	a.ask(t, fixtureRequest{Action: "edit"})
	preview := a.ask(t, fixtureRequest{Action: "preview", ID: peerA}).Preview
	if preview.Confirmation == "" || preview.Remote.ByType["notes"].Added != 1 || preview.Local.ByType["notes"].Added != 0 {
		t.Fatalf("unexpected preview: %+v", preview)
	}
	aBefore := a.ask(t, fixtureRequest{Action: "clock"}).Clocks
	bBefore := b.ask(t, fixtureRequest{Action: "clock"}).Clocks
	for _, check := range []struct {
		dev     fixtureDevice
		request fixtureRequest
	}{
		{b, fixtureRequest{Action: "prepare", ID: peerB, Token: preview.Confirmation}},
		{a, fixtureRequest{Action: "prepare", ID: peerA, Token: preview.Confirmation, Choices: map[string]exchange.Choice{"forged": exchange.Local}}},
	} {
		if got := check.dev.try(t, check.request).Error; got != errInvalidConfirmation.Error() {
			t.Fatalf("invalid confirmation returned %q", got)
		}
	}
	plan := a.ask(t, fixtureRequest{Action: "prepare", ID: peerA, Token: preview.Confirmation})
	if plan.LocalPlanSize != 0 {
		t.Fatalf("unexpected local result: %+v", plan)
	}
	if got := a.ask(t, fixtureRequest{Action: "clock"}).Clocks; !reflect.DeepEqual(got, aBefore) {
		t.Fatal("prepare mutated the initiator")
	}
	if got := b.ask(t, fixtureRequest{Action: "clock"}).Clocks; !reflect.DeepEqual(got, bBefore) {
		t.Fatal("prepare mutated the responder")
	}
	if got := a.try(t, fixtureRequest{Action: "stale-before-commit", ID: peerA, Token: preview.Confirmation}).Error; got != database.ErrPreviewStale.Error() {
		t.Fatalf("stale write returned %q", got)
	}
	if got := a.try(t, fixtureRequest{Action: "prepare", ID: peerA, Token: preview.Confirmation}).Error; got != database.ErrPreviewStale.Error() {
		t.Fatalf("old preview was reused: %q", got)
	}
	current := a.ask(t, fixtureRequest{Action: "preview", ID: peerA}).Preview
	if current.Remote.ByType["notes"].Added != 2 {
		t.Fatalf("next preview omitted post-prepare write: %+v", current)
	}
}

func TestWriteAssetsDeduplicatesAndRepairs(t *testing.T) {
	a, b, peer, _, _ := pairedPreviewFixtures(t, true)
	b.ask(t, fixtureRequest{Action: "reuse"})
	preview := a.ask(t, fixtureRequest{Action: "preview", ID: peer}).Preview
	res := a.ask(t, fixtureRequest{Action: "prepare-material", ID: peer, Token: preview.Confirmation})
	if res.AttachmentBytes != 0 {
		t.Fatalf("a cross-book attachment was retransmitted: %d bytes", res.AttachmentBytes)
	}
	a.ask(t, fixtureRequest{Action: "damage-image"})
	res = a.ask(t, fixtureRequest{Action: "prepare-material", ID: peer, Token: preview.Confirmation})
	if res.AttachmentBytes != 4 {
		t.Fatalf("expected one repaired image, received %d bytes", res.AttachmentBytes)
	}
	res = a.ask(t, fixtureRequest{Action: "prepare-material", ID: peer, Token: preview.Confirmation})
	if res.AttachmentBytes != 0 {
		t.Fatalf("verified content was retransmitted: %d bytes", res.AttachmentBytes)
	}
}

func TestWriteCredentialsAreSelectedAfterPreview(t *testing.T) {
	a, b, peer, _, _ := pairedPreviewFixtures(t, false)
	a.ask(t, fixtureRequest{Action: "save-api", Token: "qa-key-local"})
	b.ask(t, fixtureRequest{Action: "save-api", Token: "qa-key-other"})
	preview := a.ask(t, fixtureRequest{Action: "preview", ID: peer}).Preview
	bits, err := json.Marshal(preview)
	if err != nil || len(preview.Local.KeyConflicts) != 1 || strings.Contains(string(bits), "qa-key") {
		t.Fatal("preview was invalid or contained a credential")
	}
	if got := a.try(t, fixtureRequest{Action: "prepare-material", ID: peer, Token: preview.Confirmation}).Error; got != errInvalidConfirmation.Error() {
		t.Fatalf("missing choice returned %q", got)
	}
	req := fixtureRequest{Action: "prepare-material", ID: peer, Token: preview.Confirmation, Choices: map[string]exchange.Choice{"qa": exchange.Other}}
	result := a.ask(t, req)
	if !result.CredentialMatches {
		t.Fatal("the selected remote credential did not match")
	}
	b.ask(t, fixtureRequest{Action: "save-api", Token: "qa-rotated"})
	if got := a.try(t, req).Error; got != database.ErrPreviewStale.Error() {
		t.Fatalf("changed peer credential did not expire the old choice: %q", got)
	}
}
