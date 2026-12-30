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
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"hreader/services/backup"
	"hreader/services/chat"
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
	Selections        chat.APISelections
	Action, ID, Token string
	Port              int
	Local, Peer       fixtureClocks
	Choices           map[string]exchange.Choice
	Signal            string
	EnableDefault     bool
}

type fixtureResponse struct {
	ModelPreferences  map[string]config.APISelection
	Viewport          string
	Error             string
	Status            fixtureStatus
	Clocks            fixtureClocks
	Preview           Preview
	LocalPlanSize     int
	AttachmentBytes   int64
	CredentialMatches bool
	Write             WriteResult
	WriteTraffic      network.TransferStats
	Notes             int
	DefaultSync       DefaultSyncStatus
	Cursor            database.SyncCursor
	PendingRefs       int
	AutoTraces        []fixtureAutoTrace
	AutoNotices       []AutomaticNotice
	SentBodies        int
	Business          fixtureBusiness
}

type fixtureBusiness struct {
	Sessions, Pins, LinkedPins, Inline, Assets int
}

type fixtureAutoTrace struct {
	Peer        string
	Reasons     uint16
	Wait        time.Duration
	Result      WriteResult
	Diagnostics Diagnostics
	Traffic     network.TransferStats
	Failed      bool
}

type fixtureAutomatic struct {
	mu         sync.Mutex
	traces     []fixtureAutoTrace
	notices    []AutomaticNotice
	sentBodies int
}

func TestSyncPreviewFixtureDevice(t *testing.T) {
	root := os.Getenv("HREADER_SYNC_FIXTURE_ROOT")
	if root == "" {
		return
	}
	if os.Getenv("HREADER_SYNC_QA_RUNTIME") == "1" {
		home := filepath.Join(root, "runtime-home")
		t.Setenv("HOME", home)
		t.Setenv("XDG_CONFIG_HOME", home)
		t.Setenv("APPDATA", home)
		t.Setenv("USERPROFILE", home)
		conf, err := os.UserConfigDir()
		if err != nil || !strings.HasPrefix(conf, home) {
			t.Fatal("test runtime path escaped temporary profile")
		}
		if err := os.MkdirAll(conf, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(root, filepath.Join(conf, "hreader")); err != nil {
			t.Fatal(err)
		}
	}
	if err := database.Open(root, false); err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if os.Getenv("HREADER_SYNC_QA_READING_EXIT") == "1" {
		// Simulate native exit after the network and scheduler have stopped.
		defer func() {
			if err := database.EndReading("", -1); err != nil {
				t.Error(err)
			}
		}()
	}
	svc := New()
	chats := &chat.ChatService{}
	svc.OnWrite(func(notice WriteNotice) {
		for _, record := range notice.Records {
			if record.Entity == "settings" && strings.HasPrefix(record.ID, "api:") {
				if err := chat.ApplySyncedAPI(chats); err != nil {
					t.Error("isolated runtime reload failed")
				}
				break
			}
		}
	})
	identityPath := filepath.Join(root, "identity.json")
	if _, err := os.Stat(identityPath); os.IsNotExist(err) {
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
	} else if err != nil {
		t.Fatal(err)
	}
	handler := svc.Handle
	if fault := os.Getenv("HREADER_SYNC_QA_TREE_PROTOCOL"); fault != "" {
		handler = func(ctx context.Context, secret []byte, method string, raw json.RawMessage) (any, error) {
			switch method {
			case treePlanRPC:
				switch fault {
				case "old-responder":
					return nil, errors.New("unsupported RPC")
				case "old-request":
					method = "write.plan"
				case "wrong-version":
					var req writeRequest
					if err := json.Unmarshal(raw, &req); err != nil {
						return nil, err
					}
					req.Offer.Protocol = writeProtocol - 1
					raw, _ = json.Marshal(req)
				}
			case "write.plan":
				return nil, errors.New("unexpected fallback to legacy RPC")
			}
			return svc.Handle(ctx, secret, method, raw)
		}
	}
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
	if signal := os.Getenv("HREADER_SYNC_QA_LOST_COMMIT"); signal != "" {
		next := handler
		handler = func(ctx context.Context, secret []byte, method string, raw json.RawMessage) (any, error) {
			if method == "write.commit" && os.Getenv("HREADER_SYNC_QA_BEFORE_COMMIT") == "1" {
				if f, err := os.OpenFile(signal, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600); err == nil {
					_ = f.Close()
					return nil, errors.New("synthetic interruption before peer commit")
				}
			}
			value, err := next(ctx, secret, method, raw)
			if err == nil && method == "write.commit" {
				if os.Getenv("HREADER_SYNC_QA_COMMIT_ARMED") == "1" {
					if _, armErr := os.Stat(signal + ".armed"); armErr != nil {
						return value, nil
					}
				}
				f, openErr := os.OpenFile(signal, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
				if openErr == nil {
					_ = f.Close()
					if os.Getenv("HREADER_SYNC_QA_CUT_COMMIT") == "1" {
						os.Exit(77)
					}
					return nil, errors.New("synthetic lost commit receipt")
				}
			}
			return value, err
		}
	}
	if fault := os.Getenv("HREADER_SYNC_QA_ASSET_FAULT"); fault != "" {
		kind, signal, _ := strings.Cut(fault, "|")
		next := handler
		handler = func(ctx context.Context, secret []byte, method string, raw json.RawMessage) (any, error) {
			if method == "write.asset" {
				f, err := os.OpenFile(signal, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
				if err == nil {
					_ = f.Close()
					if kind == "cancel" {
						<-ctx.Done()
						return nil, ctx.Err()
					}
					value, err := next(ctx, secret, method, raw)
					if err != nil {
						return nil, err
					}
					bytes, _ := value.([]byte)
					if kind == "truncate" {
						bytes = bytes[:len(bytes)-1]
					} else if len(bytes) > 0 {
						bytes[0] ^= 0xff
					}
					return bytes, nil
				}
			}
			return next(ctx, secret, method, raw)
		}
	}
	if signal := os.Getenv("HREADER_SYNC_QA_LOST_CONFIRM"); signal != "" {
		next := handler
		handler = func(ctx context.Context, secret []byte, method string, raw json.RawMessage) (any, error) {
			v, err := next(ctx, secret, method, raw)
			if err == nil && method == "write.confirm" {
				if os.Getenv("HREADER_SYNC_QA_CONFIRM_ARMED") == "1" {
					if _, err := os.Stat(signal + ".armed"); err != nil {
						return v, nil
					}
				}
				if f, err := os.OpenFile(signal, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600); err == nil {
					_ = f.Close()
					return nil, errors.New("synthetic lost confirmation receipt")
				}
			}
			return v, err
		}
	}
	if fault := os.Getenv("HREADER_SYNC_QA_AUTO_CLOSE"); fault != "" {
		next := handler
		handler = func(ctx context.Context, secret []byte, method string, raw json.RawMessage) (any, error) {
			v, err := next(ctx, secret, method, raw)
			point, signal, _ := strings.Cut(fault, "|")
			if err != nil || method != point {
				return v, err
			}
			ch := network.ChannelFromContext(ctx)
			var req roundCommand
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
			if point == "write.ready" {
				round, err := database.LookupSyncRound(ctx, roundKey(ch, req.Ref))
				if err != nil {
					return nil, err
				}
				disk, err := readDiskWrite(round)
				if err != nil || disk.Offer.Automatic == "" {
					return v, err
				}
			} else if _, err := os.Stat(signal + ".armed"); err != nil {
				return v, nil
			}
			f, err := os.OpenFile(signal, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
			if err != nil {
				return v, nil
			}
			_ = f.Close()
			err = ch.WithWriteAuthorization(func() error {
				_, err := database.CoordinateSyncDefault(ctx, roundKey(ch, writeRef{}), 0, true)
				return err
			})
			if err != nil {
				return nil, err
			}
			if point == "write.commit" {
				return nil, errors.New("synthetic lost automatic commit receipt")
			}
			return v, nil
		}
	}
	if sig := os.Getenv("HREADER_SYNC_PAUSE_REPLY"); sig != "" {
		next := handler
		handler = func(ctx context.Context, secret []byte, method string, raw json.RawMessage) (any, error) {
			v, err := next(ctx, secret, method, raw)
			if err == nil && method == os.Getenv("HREADER_SYNC_PAUSE_METHOD") {
				if _, armed := os.Stat(sig + ".arm"); armed == nil {
					if err := os.WriteFile(sig+".waiting", nil, 0600); err != nil {
						return nil, err
					}
					if err := waitFixtureFile(ctx, sig+".done"); err != nil {
						return nil, err
					}
				}
			}
			return v, err
		}
	}
	var auto fixtureAutomatic
	connected := svc.CoordinateConnection
	if v := os.Getenv("HREADER_SYNC_QA_SCHEDULER"); v != "" {
		interval, err := time.ParseDuration(v)
		if err != nil {
			t.Fatal(err)
		}
		scheduler := svc.StartAutomaticSync(interval, func(notice AutomaticNotice) {
			auto.mu.Lock()
			defer auto.mu.Unlock()
			auto.notices = append(auto.notices, notice)
		})
		defer scheduler.Close()
		scheduler.observe = func(trace automaticTrace) {
			auto.mu.Lock()
			defer auto.mu.Unlock()
			auto.traces = append(auto.traces, fixtureAutoTrace{trace.peer, trace.reasons, trace.wait, trace.result, trace.preview, trace.transfer, trace.err != nil})
		}
		next := handler
		handler = func(ctx context.Context, secret []byte, method string, raw json.RawMessage) (any, error) {
			v, err := next(ctx, secret, method, raw)
			if page, ok := v.(bodyPage); err == nil && ok && !page.Stale {
				var req bodyRequest
				if json.Unmarshal(raw, &req) == nil {
					auto.mu.Lock()
					for _, region := range req.Regions {
						if region.Offset == 0 {
							auto.sentBodies++
						}
					}
					auto.mu.Unlock()
				}
			}
			return v, err
		}
		connected = scheduler.Connected
	}
	manager, err := network.Start(identityPath, handler, database.RevokeSyncPeer, connected)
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
	var releaseAnswer func()
	for scanner.Scan() {
		var req fixtureRequest
		var res fixtureResponse
		err = json.Unmarshal(scanner.Bytes(), &req)
		if err == nil {
			if req.Action == "start-answer" {
				releaseAnswer, err = (database.Session{Book: peerTestBook, ID: "shared-session"}).BeginActivity()
			} else if req.Action == "end-answer" {
				releaseAnswer()
				releaseAnswer = nil
			} else if req.Action == "scheduler-evidence" {
				auto.mu.Lock()
				res.AutoTraces = slices.Clone(auto.traces)
				res.AutoNotices = slices.Clone(auto.notices)
				res.SentBodies, auto.sentBodies = auto.sentBodies, 0
				auto.traces, auto.notices = nil, nil
				auto.mu.Unlock()
			} else {
				err = handlePreviewFixture(t.Context(), manager, svc, chats, db, req, &res)
			}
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

func handlePreviewFixture(ctx context.Context, manager *network.Manager, svc *Service, chats *chat.ChatService, db *sql.DB, req fixtureRequest, res *fixtureResponse) error {
	switch req.Action {
	case "default-permission", "default-queued":
		ch, err := manager.PreviewChannel(req.ID)
		if err != nil {
			return err
		}
		if req.Action == "default-permission" {
			res.Write.ID, err = defaultSyncPermission(ctx, ch)
			return err
		}
		return ch.WithWriteAuthorization(func() error {
			if err := requireDefaultSyncPermission(ctx, ch, req.Token); err != nil {
				return err
			}
			res.Notes++
			return nil
		})
	case "default-sync":
		ch, err := manager.PreviewChannel(req.ID)
		if err != nil {
			return err
		}
		res.DefaultSync = svc.DefaultSyncStatus(ctx, ch)
		return nil
	case "overlap-close", "overlap-preview":
		// Hold the remote reply until the local operation has started.
		closing := req.Action == "overlap-close"
		action := "default-sync"
		if closing {
			action = "auto"
		}
		done := make(chan error, 1)
		var first fixtureResponse
		go func() {
			done <- handlePreviewFixture(ctx, manager, svc, chats, db, fixtureRequest{Action: action, ID: req.ID}, &first)
		}()
		if err := waitFixtureFile(ctx, req.Token+".waiting"); err != nil {
			return err
		}
		release := func() error { return os.WriteFile(req.Token+".done", nil, 0600) }
		if closing {
			err := handlePreviewFixture(ctx, manager, svc, chats, db, fixtureRequest{Action: "default-close", ID: req.ID}, res)
			if e := release(); e != nil {
				return e
			}
			if err != nil {
				return err
			}
			if err := <-done; !errors.Is(err, database.ErrPreviewStale) {
				return fmt.Errorf("expected retired preparation, got %v", err)
			}
			return nil
		}
		// Release independently: preview should queue behind the in-flight query.
		released := make(chan error, 1)
		time.AfterFunc(75*time.Millisecond, func() { released <- release() })
		err := handlePreviewFixture(ctx, manager, svc, chats, db, fixtureRequest{Action: "preview", ID: req.ID}, res)
		if e := <-released; e != nil {
			return e
		}
		if e := <-done; e != nil {
			return e
		}
		if first.DefaultSync.Local != "on" {
			return errors.New("failed concurrent state check")
		}
		return err
	case "read-pending-canceled":
		ch, err := manager.PreviewChannel(req.ID)
		if err != nil {
			return err
		}
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		res.Write = WriteResult{ID: req.Token, Local: database.RoundConfirmed, Peer: database.RoundConfirmed}
		res.Write.readPending(canceled, ch)
		res.DefaultSync = svc.DefaultSyncStatus(canceled, ch)
		return nil
	case "default-close":
		err := manager.WithPairedPeer(req.ID, func(local, generation string) error {
			_, err := database.CoordinateSyncDefault(ctx, database.SyncRoundKey{Local: local, Peer: req.ID, Generation: generation}, 0, true)
			return err
		})
		if err == nil {
			if ch, err := manager.PreviewChannel(req.ID); err == nil {
				if svc.automatic != nil {
					svc.automatic.SettingClosed(ch)
				}
				svc.NotifyDefaultSyncClosed(ch)
			}
		}
		return err
	case "model-preferences":
		res.ModelPreferences = chats.GetAPISettings().Preferences
		return nil
	case "save-selection":
		_, err := chats.SaveAPISelections(req.Selections)
		return err
	case "start-runtime":
		if os.Getenv("HREADER_SYNC_QA_RUNTIME") != "1" {
			return errors.New("runtime requires an isolated fixture home")
		}
		return chat.InitializeAfterStorage(chats)
	case "ask-runtime":
		session, err := chats.CreateSession("library", "", "Synthetic sync runtime")
		if err != nil {
			return err
		}
		_, err = chats.SendMessageInSession("library", "", session.SessionID, "Synthetic sync question", nil)
		return err
	case "auto":
		ch, err := manager.PreviewChannel(req.ID)
		if err != nil {
			return err
		}
		res.Write, err = svc.automaticWrite(ctx, ch)
		return err
	case "cursor":
		ch, err := manager.PreviewChannel(req.ID)
		if err != nil {
			return err
		}
		key := roundKey(ch, writeRef{})
		v, err := database.CurrentVersion(ctx)
		if err != nil {
			return err
		}
		base, err := database.ReadSyncBaseline(ctx, key.Local, key.Peer, key.Scope, v)
		if err != nil {
			return err
		}
		if req.Signal == "received" {
			res.Cursor = base.Received[req.Token]
		} else {
			res.Cursor = base.Acknowledged[req.Token]
		}
		return nil
	case "pending-evidence":
		var raw string
		if err := db.QueryRowContext(ctx, `SELECT coalesce(group_concat(refs),'') FROM sync_pending_configs WHERE peer_id=?`, req.ID).Scan(&raw); err != nil {
			return err
		}
		for _, secret := range []string{"qa-d2-secret-local", "qa-d2-secret-remote", "qa-d2-secret-independent"} {
			if strings.Contains(raw, secret) {
				return errors.New("plaintext in pending index")
			}
		}
		if strings.Contains(raw, "api:key:qa") {
			res.PendingRefs++
		}
		if strings.Contains(raw, "api:sidebar") {
			res.PendingRefs++
		}
		return nil
	case "note-origin":
		return db.QueryRowContext(ctx, `SELECT count(*) FROM change_log WHERE device_id=? AND origin_seq=? AND entity='notes'`, req.Token, req.Port).Scan(&res.Notes)
	case "api-edit":
		path := filepath.Join(os.Getenv("HREADER_SYNC_FIXTURE_ROOT"), "data", "providers.json")
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var api config.APISettings
		if err = json.Unmarshal(data, &api); err != nil {
			return err
		}
		if len(api.Profiles) == 0 {
			return errors.New("fixture lacks API profile")
		}
		switch req.Signal {
		case "key":
			api.Profiles[0].APIKey = req.Token
		case "model":
			api.Sidebar = config.APISelection{ProfileID: "qa", Model: "model2"}
		case "independent":
			profile := config.APIProfile{ID: "independent", Provider: "openai", BaseURL: "https://independent.example.test/v1"}
			profile.APIKey = req.Token
			api.Profiles = append(api.Profiles, profile)
		}
		data, err = json.Marshal(api)
		if err != nil {
			return err
		}
		records := map[string]any{"sidebar": api.Sidebar, "inline": api.Inline}
		for _, profile := range api.Profiles {
			records["key:"+profile.ID] = profile.APIKey
			profile.APIKey = ""
			records["profile:"+profile.ID] = profile
		}
		return database.TrackSettings("api", records, func() error { return os.WriteFile(path, data, 0600) })
	case "api-value":
		data, err := os.ReadFile(filepath.Join(os.Getenv("HREADER_SYNC_FIXTURE_ROOT"), "data", "providers.json"))
		if err != nil {
			return err
		}
		var api config.APISettings
		if err = json.Unmarshal(data, &api); err != nil {
			return err
		}
		res.CredentialMatches = api.Sidebar.Model == req.Signal
		for _, profile := range api.Profiles {
			if profile.ID == req.ID {
				res.CredentialMatches = res.CredentialMatches && profile.APIKey == req.Token
				return nil
			}
		}
		res.CredentialMatches = false
		return nil
	case "default-stored-round":
		return db.QueryRowContext(ctx, `SELECT confirmed_round FROM sync_defaults WHERE peer_id=?`, req.ID).Scan(&res.Write.ID)
	case "default-stale-state":
		ch, err := manager.PreviewChannel(req.ID)
		if err != nil {
			return err
		}
		var response database.SyncDefault
		return ch.Call(ctx, "defaultSync.state", database.SyncDefault{ConfirmedRound: req.Token}, &response)
	case "cancel-preview", "expire-preview":
		ch, err := manager.PreviewChannel(req.ID)
		if err != nil {
			return err
		}
		if req.Action == "cancel-preview" {
			svc.CancelWritePreview(ch, req.Token)
		} else {
			svc.mu.Lock()
			entry := svc.writePreviews[req.Token]
			entry.created = time.Now().Add(-writePreviewTTL)
			svc.writePreviews[req.Token] = entry
			svc.mu.Unlock()
		}
		return nil
	case "grant":
		return manager.SetAccess(req.ID, nil, req.Token != "off", req.EnableDefault, func(local, generation string) error {
			_, err := database.CoordinateSyncDefault(ctx, database.SyncRoundKey{Local: local, Peer: req.ID, Generation: generation}, 0, true)
			return err
		})
	case "save-scope":
		scope := "library"
		if req.ID != "" {
			scope = "book"
		}
		return (database.Session{Book: req.ID, ID: req.Token}).Save(map[string]any{
			"session_id": req.Token, "scope_type": scope, "libraryId": req.Signal,
			"messages": []any{map[string]any{"role": "user", "content": "QA " + req.Token}},
		})
	case "check-scope":
		var doc struct {
			LibraryID string
			Messages  []struct{ Content string }
		}
		if err := (database.Session{Book: req.ID, ID: req.Token}).Load(&doc); err != nil {
			return err
		}
		if doc.LibraryID != req.Signal || len(doc.Messages) != 1 || doc.Messages[0].Content != "QA "+req.Token {
			return errors.New("fixture message mismatch")
		}
		return nil
	case "unpair":
		return manager.Update(req.ID, "", 0, true)
	case "status":
		return json.Unmarshal([]byte(manager.Status()), &res.Status)
	case "connect":
		return manager.ConnectManual("127.0.0.1", req.Port)
	case "decide":
		return manager.Decide(req.Token, true, []string{"qa", "new"}, true, true)
	case "preview":
		ch, err := manager.PreviewChannel(req.ID)
		if err != nil {
			return err
		}
		res.Preview, err = svc.Preview(ctx, ch)
		return err
	case "confirm", "confirm-cancel", "resume":
		ch, err := manager.PreviewChannel(req.ID)
		if err != nil {
			return err
		}
		before := ch.TransferStats()
		defer func() {
			after := ch.TransferStats()
			res.WriteTraffic = network.TransferStats{SentBytes: after.SentBytes - before.SentBytes, ReceivedBytes: after.ReceivedBytes - before.ReceivedBytes}
		}()
		if req.Action == "confirm-cancel" {
			pauseContext, stop := context.WithCancel(ctx)
			defer stop()
			done := make(chan struct{})
			go func() {
				defer close(done)
				if waitFixtureFile(pauseContext, req.Signal) == nil {
					stop()
				}
			}()
			res.Write, err = svc.ConfirmWrite(pauseContext, ch, req.Token, req.Choices)
			stop()
			<-done
		} else if req.Action == "confirm" {
			res.Write, err = svc.ConfirmWrite(ctx, ch, req.Token, req.Choices, req.EnableDefault)
		} else {
			res.Write, err = svc.ResumeWrite(ctx, ch)
		}
		return err
	case "replay-commit":
		ch, err := manager.PreviewChannel(req.ID)
		if err != nil {
			return err
		}
		pair := roundKey(ch, writeRef{})
		var id, manifest string
		if err := db.QueryRow("SELECT id,manifest FROM sync_manual_rounds WHERE local_id=? AND peer_id=? AND state='confirmed' ORDER BY rowid DESC LIMIT 1", pair.Local, pair.Peer).Scan(&id, &manifest); err != nil {
			return err
		}
		ref := writeRef{id, manifest}
		round, err := database.LookupSyncRound(ctx, roundKey(ch, ref))
		if err != nil {
			return err
		}
		if req.Token == "corrupt" {
			ref.Manifest = strings.Repeat("f", 64)
		}
		release, err := ch.BeginComparison(ctx)
		if err != nil {
			return err
		}
		defer release()
		status, err := callWriteRound(ctx, ch, "write.commit", roundCommand{Ref: ref, Receipt: round.Receipt})
		res.Write = WriteResult{ID: status.Ref.ID, Peer: status.State}
		return err
	case "export-conflict":
		return backup.Export(ctx, req.Token, backup.Options{Full: true, Providers: true}, nil)
	case "import-conflict":
		archive, err := backup.Prepare(ctx, req.Token)
		if err != nil {
			return err
		}
		defer archive.Close()
		preview, err := archive.Preview(ctx, req.Signal)
		if err != nil {
			return err
		}
		res.PendingRefs = len(preview.Conflicts)
		choices := map[string]string{}
		for id, choice := range req.Choices {
			choices[id] = string(choice)
		}
		_, err = archive.Commit(ctx, choices, false)
		return err
	case "missed-note":
		_, err := db.Exec(`INSERT INTO notes(book_hash,id,payload) VALUES(?,?,'{"text":"synthetic missed event"}')`, peerTestBook, req.Token)
		return err
	case "scheduler-probe":
		if svc.automatic == nil {
			return errors.New("scheduler is absent")
		}
		svc.automatic.SetCheckInterval(time.Duration(req.Port) * time.Millisecond)
		return nil
	case "notes":
		return db.QueryRow("SELECT count(*) FROM notes WHERE book_hash=?", peerTestBook).Scan(&res.Notes)
	case "fill-to":
		for {
			v, err := database.CurrentVersion(ctx)
			if err != nil {
				return err
			}
			if v.Sequence == int64(req.Port) {
				return nil
			}
			if v.Sequence > int64(req.Port) {
				return errors.New("fixture exceeded fixed sequence")
			}
			if err := database.ChangeRecord(database.Notes, peerTestBook, "baseline-fill", func([]byte) (any, error) {
				return map[string]string{"text": fmt.Sprint(v.Sequence)}, nil
			}); err != nil {
				return err
			}
		}
	case "late-note":
		return database.ChangeRecord(database.Notes, peerTestBook, req.Token, func([]byte) (any, error) {
			return map[string]string{"text": "note changed after first device committed"}, nil
		})
	case "confirmed-local-sequence":
		ch, err := manager.PreviewChannel(req.ID)
		if err != nil {
			return err
		}
		v, err := database.CurrentVersion(ctx)
		if err != nil {
			return err
		}
		local, peer := ch.PeerIdentities()
		b, err := database.ReadSyncBaseline(ctx, local, peer, database.FullSyncScope, v)
		res.Notes = int(b.LocalSeq)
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
		p, err := svc.prepareWrite(ctx, ch, req.Token, req.Choices, false)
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
	case "legacy-prompts":
		p := config.PromptSettings{Version: 1, Sidebar: req.Token, Inline: req.Signal}
		data, err := json.Marshal(p)
		if err != nil {
			return err
		}
		if err = os.WriteFile(filepath.Join(os.Getenv("HREADER_SYNC_FIXTURE_ROOT"), database.PromptFile), data, 0600); err != nil {
			return err
		}
		return database.TrackSettings("prompts", p.Entries(), nil)
	case "save-prompt":
		var text *string
		if req.Token != "" {
			text = &req.Token
		}
		_, err := (&config.PromptService{}).Save(req.ID, text)
		return err
	case "save-api", "move-api", "profile-api":
		url := "https://example.test/v1"
		if strings.HasPrefix(req.Signal, "http://127.0.0.1:") {
			url = req.Signal
		}
		if req.Action == "move-api" {
			url = "https://different.example.test/v1"
		}
		profile := config.APIProfile{ID: "qa", Provider: "openai", BaseURL: url, APIKey: req.Token}
		var sel config.APISelection
		if req.Action == "profile-api" {
			if req.ID != "" {
				profile.ID = req.ID
			}
			profile.Name, profile.Models = "QA", []string{"model1", "model2"}
			sel = config.APISelection{ProfileID: profile.ID, Model: "model1"}
		}
		data, err := json.Marshal(config.APISettings{Version: 2, Profiles: []config.APIProfile{profile}, Sidebar: sel, Inline: sel})
		if err != nil {
			return err
		}
		profile.APIKey = ""
		return database.TrackSettings("api", map[string]any{
			"profile:" + profile.ID: profile, "key:" + profile.ID: req.Token, "sidebar": sel, "inline": sel,
		}, func() error {
			path := filepath.Join(os.Getenv("HREADER_SYNC_FIXTURE_ROOT"), "data", "providers.json")
			return os.WriteFile(path, data, 0600)
		})
	case "has-selected-api":
		data, err := os.ReadFile(filepath.Join(os.Getenv("HREADER_SYNC_FIXTURE_ROOT"), "data", "providers.json"))
		if err != nil {
			return err
		}
		var settings config.APISettings
		if err := json.Unmarshal(data, &settings); err != nil {
			return err
		}
		res.CredentialMatches = len(settings.Profiles) == 1 && settings.Profiles[0].APIKey == req.Token
		return nil
	case "block-asset-disk", "unblock-asset-disk":
		hash := fmt.Sprintf("%x", sha256.Sum256([]byte{0xff, 0xd8, 0xff, 0xd9}))
		dir := filepath.Join(os.Getenv("HREADER_SYNC_FIXTURE_ROOT"), "data", "assets")
		if req.Action == "unblock-asset-disk" {
			return os.Remove(filepath.Join(dir, hash[:2]))
		}
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, hash[:2]), nil, 0600)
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
	case "tree-delete", "tree-offline-child":
		s := database.Session{Book: peerTestBook, ID: "shared-session"}
		var doc map[string]any
		if err := s.Load(&doc); err != nil {
			return err
		}
		msgs := doc["messages"].([]any)
		if req.Action == "tree-delete" {
			msgs[4].(map[string]any)["deleted"] = true
			return s.Save(doc)
		}
		doc["messages"] = append(msgs, map[string]any{"role": "user", "nodeId": "offline", "parentId": "base-4", "content": "offline", "readingPage": 7})
		doc["stateTip"] = "offline"
		doc["llm_state_json"] = `{"turns":[]}`
		return s.SaveWithPins(doc, nil, []map[string]any{
			{"id": "offline", "sessionId": s.ID, "messageIndex": 5, "nodeId": "offline", "pageNum": 7},
			{"id": "old", "sessionId": s.ID, "messageIndex": 4, "nodeId": "base-4", "pageNum": 7},
		})
	case "fork", "fork-pin":
		s := database.Session{Book: peerTestBook, ID: "shared-session"}
		var obj map[string]any
		if err := s.Load(&obj); err != nil {
			return err
		}
		node := digest([]byte(req.Token))
		obj["messages"] = append(obj["messages"].([]any), map[string]any{"role": "user", "content": req.Token, "nodeId": node, "parentId": "base-4"})
		if req.Action == "fork-pin" {
			return s.SaveWithPins(obj, nil, []map[string]any{{"id": req.Token, "sessionId": "shared-session", "messageIndex": 5, "nodeId": node, "pageNum": 1}})
		}
		return s.Save(obj)
	case "inline-sample":
		return (database.Session{Book: peerTestBook, Inline: true, ID: "inline-sample"}).Save(map[string]any{
			"id": "inline-sample", "anchor": map[string]any{"pageNum": 1, "x": 0.25, "y": 0.5, "quote": "synthetic excerpt"},
			"messages": []map[string]string{{"role": "user", "content": "synthetic question"}, {"role": "assistant", "content": "synthetic reply"}},
		})
	case "business":
		if err := db.QueryRow(`SELECT
			(SELECT count(*) FROM chat_sessions),
			(SELECT count(*) FROM annotations),
			(SELECT count(*) FROM annotations a WHERE json_extract(a.payload,'$.sessionId')='shared-session'
    AND EXISTS(SELECT 1 FROM chat_messages m WHERE m.session_key='chat:'||a.book_hash||':shared-session'
    AND json_extract(m.payload,'$.nodeId')=json_extract(a.payload,'$.nodeId') AND json_extract(m.payload,'$.content')=a.id)),
			(SELECT count(*) FROM inline_anchors),
			(SELECT count(*) FROM assets)`).Scan(&res.Business.Sessions, &res.Business.Pins, &res.Business.LinkedPins, &res.Business.Inline, &res.Business.Assets); err != nil {
			return err
		}
		if res.Business.Assets > 0 {
			hash := fmt.Sprintf("%x", sha256.Sum256([]byte{0xff, 0xd8, 0xff, 0xd9}))
			data, err := os.ReadFile(assetPath(filepath.Join(os.Getenv("HREADER_SYNC_FIXTURE_ROOT"), "data"), hash))
			if err != nil || fmt.Sprintf("%x", sha256.Sum256(data)) != hash {
				return errors.New("fixture image failed on-disk verification")
			}
		}
		return nil
	case "shared-message-count":
		return db.QueryRow("SELECT count(*) FROM chat_messages WHERE session_key=?", "chat:"+peerTestBook+":shared-session").Scan(&res.Notes)
	case "details":
		return db.QueryRow("SELECT count(*) FROM chat_sessions").Scan(&res.Notes)
	case "pos":
		return db.QueryRow("SELECT origin_seq FROM change_log WHERE record_id=? ORDER BY seq DESC LIMIT 1", req.Token).Scan(&res.Notes)
	case "begin-read":
		view, err := database.BeginReading(peerTestBook, "Test.pdf")
		res.Write.ID = view.Token
		return err
	case "track-read":
		return database.TrackReadingPage(req.Token, req.Port)
	case "end-read":
		return database.EndReading(req.Token, req.Port)
	case "viewport-write", "viewport-read":
		view, err := database.BeginReading(peerTestBook, "Test.pdf")
		if err != nil {
			return err
		}
		if req.Action == "viewport-read" {
			res.Viewport = view.Viewport
			res.Notes = view.State.Page
			return database.EndReading(view.Token, 0)
		}
		if err = database.TrackViewport(view.Token, req.Port, req.Token); err != nil {
			return err
		}
		if _, err = database.SaveActiveProgress(view.Token, req.Port, view.State.Revision); err != nil {
			return err
		}
		return database.EndReading(view.Token, 0)
	case "progress-review":
		return database.SaveProgress(peerTestBook, "Test.pdf", req.Port)
	case "read-review":
		var err error
		res.Notes, err = database.Progress(peerTestBook)
		return err
	case "del-review":
		return database.ChangeRecord(database.Notes, peerTestBook, "shared-note", func([]byte) (any, error) { return nil, nil })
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
	stop  func()
	root  string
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
	stopped := false
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		_ = in.Close()
		if err := cmd.Wait(); err != nil && ctx.Err() == nil {
			if !slices.Contains(env, "HREADER_SYNC_QA_CUT_COMMIT=1") || cmd.ProcessState.ExitCode() != 77 {
				t.Error(err)
			}
		}
	}
	t.Cleanup(stop)
	return fixtureDevice{stdin: in, out: bufio.NewReader(out), root: root, stop: stop}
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
		messages[i] = map[string]string{"role": "user", "content": strings.Repeat("test ", 36<<10), "nodeId": fmt.Sprintf("base-%d", i)}
		if i > 0 {
			messages[i]["parentId"] = fmt.Sprintf("base-%d", i-1)
		}
	}
	if err := (database.Session{Book: peerTestBook, ID: "shared-session"}).Save(map[string]any{"session_id": "shared-session", "treeVersion": 1, "messages": messages}); err != nil {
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
	peerA, peerB = connectWriteFixtures(t, ctx, a, b)

	ac := a.ask(t, fixtureRequest{Action: "clock"}).Clocks
	bc := b.ask(t, fixtureRequest{Action: "clock"}).Clocks
	if len(ac.Sources) == 0 || !reflect.DeepEqual(ac.Sources, bc.Sources) {
		t.Fatal("backup did not preserve the same source checkpoints")
	}
	seed = func() {
		a.ask(t, fixtureRequest{Action: "seed", Token: peerB, ID: peerA, Local: ac, Peer: bc})
		b.ask(t, fixtureRequest{Action: "seed", Token: peerA, ID: peerB, Local: bc, Peer: ac})
	}
	return a, b, peerA, peerB, seed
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

func TestWriteEstablishesRealBaseline(t *testing.T) {
	for _, firstDiffers := range []bool{false, true} {
		t.Run(fmt.Sprint(firstDiffers), func(t *testing.T) {
			a, b, peerA, peerB, _ := pairedPreviewFixtures(t, false)
			if firstDiffers {
				a.ask(t, fixtureRequest{Action: "edit"})
			}
			start := time.Now()
			preview := a.ask(t, fixtureRequest{Action: "preview", ID: peerA}).Preview
			first := a.ask(t, fixtureRequest{Action: "confirm", ID: peerA, Token: preview.Confirmation})
			if first.Write.Local != database.RoundConfirmed || first.Write.Peer != database.RoundConfirmed {
				t.Fatalf("first commit: %+v", first.Write)
			}
			quiet := b.ask(t, fixtureRequest{Action: "preview", ID: peerB}).Preview
			if d := quiet.Diagnostics; d.Mode != "增量核对" || d.BodyRecords != 0 || d.LocalMetrics.Snapshots != 0 || d.RemoteMetrics.Snapshots != 0 {
				t.Fatalf("real confirmed baseline did not produce an empty increment: %+v", d)
			}
			t.Logf("first confirm plus empty preview took %s; preview sent=%d received=%d bodies=%d; confirm sent=%d received=%d; empty sent=%d received=%d snapshots=%d/%d",
				time.Since(start), preview.Diagnostics.SentBytes, preview.Diagnostics.ReceivedBytes, preview.Diagnostics.BodyRecords,
				first.WriteTraffic.SentBytes, first.WriteTraffic.ReceivedBytes, quiet.Diagnostics.SentBytes, quiet.Diagnostics.ReceivedBytes,
				quiet.Diagnostics.LocalMetrics.Snapshots, quiet.Diagnostics.RemoteMetrics.Snapshots)
			if !firstDiffers {
				a.ask(t, fixtureRequest{Action: "edit"})
				singleStarted := time.Now()
				one := b.ask(t, fixtureRequest{Action: "preview", ID: peerB}).Preview
				if one.Diagnostics.Mode != "增量核对" || one.Diagnostics.BodyRecords != 1 || one.Local.ByType["notes"].Added != 1 {
					t.Fatalf("single changed note was not the only body: %+v", one)
				}
				written := b.ask(t, fixtureRequest{Action: "confirm", ID: peerB, Token: one.Confirmation})
				t.Logf("single note took %s; preview sent=%d received=%d bodies=%d snapshots=%d/%d; confirm sent=%d received=%d attachment=%d/%d",
					time.Since(singleStarted), one.Diagnostics.SentBytes, one.Diagnostics.ReceivedBytes, one.Diagnostics.BodyRecords,
					one.Diagnostics.LocalMetrics.Snapshots, one.Diagnostics.RemoteMetrics.Snapshots,
					written.WriteTraffic.SentBytes, written.WriteTraffic.ReceivedBytes, written.Write.AttachmentBytes, written.Write.PeerAttachmentBytes)
			}
			for _, d := range []fixtureDevice{a, b} {
				if got := d.ask(t, fixtureRequest{Action: "notes"}).Notes; got != 2 {
					t.Fatalf("device has %d notes, want 2", got)
				}
			}
		})
	}
}

func TestWriteResumesAfterLostCommitReceiptAndRestart(t *testing.T) {
	signal := filepath.Join(t.TempDir(), "first-commit")
	a, b, peerA, peerB, _ := pairedPreviewFixtures(t, false, "HREADER_SYNC_QA_LOST_COMMIT="+signal)
	a.ask(t, fixtureRequest{Action: "edit"})
	preview := a.ask(t, fixtureRequest{Action: "preview", ID: peerA}).Preview
	first := a.try(t, fixtureRequest{Action: "confirm", ID: peerA, Token: preview.Confirmation})
	if first.Error == "" || first.Write.Local != database.RoundPrepared || first.Write.Peer != "" {
		t.Fatalf("lost receipt did not leave an observable partial round: %+v", first)
	}
	if got := b.ask(t, fixtureRequest{Action: "notes"}).Notes; got != 2 {
		t.Fatalf("responder did not commit before simulated receipt loss: %d", got)
	}
	a, b = restartWriteFixtures(t, a, b, peerA, peerB)
	resume := a.ask(t, fixtureRequest{Action: "resume", ID: peerA}).Write
	if resume != (WriteResult{ID: first.Write.ID, Local: database.RoundConfirmed, Peer: database.RoundConfirmed}) {
		t.Fatalf("recovery did not complete the original batch: %+v", resume)
	}
	quiet := b.ask(t, fixtureRequest{Action: "preview", ID: peerB}).Preview
	if quiet.Diagnostics.Mode != "增量核对" || quiet.Diagnostics.BodyRecords != 0 || quiet.Diagnostics.LocalMetrics.Snapshots != 0 {
		t.Fatalf("recovery did not publish the common baseline: %+v", quiet)
	}
}

func TestWriteCommittedUpperDoesNotAcknowledgeNextWrite(t *testing.T) {
	for _, id := range []string{"independent", "baseline-fill"} {
		t.Run(id, func(t *testing.T) {
			signal := filepath.Join(t.TempDir(), "first-commit")
			a, b, peerA, peerB, _ := pairedPreviewFixtures(t, false, "HREADER_SYNC_QA_LOST_COMMIT="+signal)
			b.ask(t, fixtureRequest{Action: "fill-to", Port: 100})
			preview := a.ask(t, fixtureRequest{Action: "preview", ID: peerA}).Preview
			first := a.try(t, fixtureRequest{Action: "confirm", ID: peerA, Token: preview.Confirmation})
			if first.Error == "" || first.Write.Local != database.RoundPrepared {
				t.Fatalf("did not interrupt an original prepared round: %+v", first)
			}
			b.ask(t, fixtureRequest{Action: "late-note", Token: id})
			if got := b.ask(t, fixtureRequest{Action: "clock"}).Clocks.Version.Sequence; got != 101 {
				t.Fatalf("new write landed at %d, want 101", got)
			}
			a.ask(t, fixtureRequest{Action: "resume", ID: peerA})
			if confirmed := b.ask(t, fixtureRequest{Action: "confirmed-local-sequence", ID: peerB}).Notes; confirmed != 100 {
				t.Fatalf("original round acknowledged %d, want 100", confirmed)
			}
			next := a.ask(t, fixtureRequest{Action: "preview", ID: peerA}).Preview
			want := Counts{Added: 1}
			if id == "baseline-fill" {
				want = Counts{Updated: 1}
			}
			if next.Diagnostics.Mode != "增量核对" || next.Diagnostics.BodyRecords != 1 || next.Local.ByType["notes"] != want {
				t.Fatalf("next round missed the write outside the original upper bound: %+v", next)
			}
			a.ask(t, fixtureRequest{Action: "confirm", ID: peerA, Token: next.Confirmation})
		})
	}
}

func TestWritePartialStaleRequiresAnotherConfirmation(t *testing.T) {
	signal := filepath.Join(t.TempDir(), "first-commit")
	a, b, peerA, _, _ := pairedPreviewFixtures(t, false, "HREADER_SYNC_QA_LOST_COMMIT="+signal)
	a.ask(t, fixtureRequest{Action: "edit"})
	preview := a.ask(t, fixtureRequest{Action: "preview", ID: peerA}).Preview
	if first := a.try(t, fixtureRequest{Action: "confirm", ID: peerA, Token: preview.Confirmation}); first.Error == "" {
		t.Fatal("did not lose the receipt")
	}
	a.ask(t, fixtureRequest{Action: "late-note", Token: "new-before-resume"})
	res := a.try(t, fixtureRequest{Action: "resume", ID: peerA})
	if res.Error != database.ErrPreviewStale.Error() || res.Write.Peer != database.RoundCommitted {
		t.Fatalf("stale pending direction was applied or committed peer evidence was lost: %+v", res)
	}
	next := a.ask(t, fixtureRequest{Action: "preview", ID: peerA}).Preview
	if next.Remote.ByType["notes"].Added != 1 {
		t.Fatalf("re-comparison missed the remaining note: %+v", next)
	}
	if got := b.ask(t, fixtureRequest{Action: "notes"}).Notes; got != 2 {
		t.Fatalf("the peer's original commit changed during re-comparison: %d", got)
	}
	a.ask(t, fixtureRequest{Action: "confirm", ID: peerA, Token: next.Confirmation})
}

func TestWriteAssetFaultsLeaveTheOriginalLinkReusable(t *testing.T) {
	for _, fault := range []string{"truncate", "hash", "cancel"} {
		t.Run(fault, func(t *testing.T) {
			signal := filepath.Join(t.TempDir(), "asset-request")
			a, b, peer, _, _ := pairedPreviewFixtures(t, false, "HREADER_SYNC_QA_ASSET_FAULT="+fault+"|"+signal)
			b.ask(t, fixtureRequest{Action: "reuse"})
			beforeA := a.ask(t, fixtureRequest{Action: "clock"}).Clocks
			beforeB := b.ask(t, fixtureRequest{Action: "clock"}).Clocks
			preview := a.ask(t, fixtureRequest{Action: "preview", ID: peer}).Preview
			action := "confirm"
			if fault == "cancel" {
				action = "confirm-cancel"
			}
			failed := a.try(t, fixtureRequest{Action: action, ID: peer, Token: preview.Confirmation, Signal: signal})
			if failed.Error == "" || !reflect.DeepEqual(beforeA, a.ask(t, fixtureRequest{Action: "clock"}).Clocks) ||
				!reflect.DeepEqual(beforeB, b.ask(t, fixtureRequest{Action: "clock"}).Clocks) {
				t.Fatalf("fault changed business data or confirmed a position: %+v", failed)
			}
			fixed := a.ask(t, fixtureRequest{Action: "confirm", ID: peer, Token: preview.Confirmation})
			if fixed.Write.Local != database.RoundConfirmed || fixed.Write.Peer != database.RoundConfirmed || fixed.Write.AttachmentBytes != 4 {
				t.Fatalf("original confirmation did not recover on the paired link: %+v", fixed.Write)
			}
		})
	}
}

func TestWriteCredentialChoicesAndCommonVersionBothDirections(t *testing.T) {
	a, b, peerA, peerB, _ := pairedPreviewFixtures(t, false)
	a.ask(t, fixtureRequest{Action: "save-api", Token: "qa-key-local"})
	b.ask(t, fixtureRequest{Action: "save-api", Token: "qa-key-other"})
	first := b.ask(t, fixtureRequest{Action: "preview", ID: peerB}).Preview
	b.ask(t, fixtureRequest{Action: "confirm", ID: peerB, Token: first.Confirmation, Choices: map[string]exchange.Choice{"qa": exchange.Local}})
	for _, d := range []fixtureDevice{a, b} {
		if !d.ask(t, fixtureRequest{Action: "has-selected-api", Token: "qa-key-other"}).CredentialMatches {
			t.Fatal("responder-facing local choice did not propagate to both sides")
		}
	}
	a.ask(t, fixtureRequest{Action: "save-api", Token: "qa-one-device"})
	one := a.ask(t, fixtureRequest{Action: "preview", ID: peerA}).Preview
	if len(one.Local.KeyConflicts)+len(one.Remote.KeyConflicts) != 0 {
		t.Fatal("common version did not resolve a single device's change")
	}
	a.ask(t, fixtureRequest{Action: "confirm", ID: peerA, Token: one.Confirmation})
	if !b.ask(t, fixtureRequest{Action: "has-selected-api", Token: "qa-one-device"}).CredentialMatches {
		t.Fatal("one-sided credential change was not propagated")
	}
	a.ask(t, fixtureRequest{Action: "save-api", Token: "qa-new-local"})
	b.ask(t, fixtureRequest{Action: "save-api", Token: "qa-new-remote"})
	both := a.ask(t, fixtureRequest{Action: "preview", ID: peerA}).Preview
	if len(both.Local.KeyConflicts) != 1 || len(both.Remote.KeyConflicts) != 1 {
		t.Fatal("concurrent credential changes did not need a choice")
	}
	b.ask(t, fixtureRequest{Action: "move-api", Token: "qa-new-remote"})
	if got := a.try(t, fixtureRequest{Action: "confirm", ID: peerA, Token: both.Confirmation, Choices: map[string]exchange.Choice{"qa": exchange.Other}}).Error; got != database.ErrPreviewStale.Error() {
		t.Fatalf("endpoint change did not invalidate the former choice: %q", got)
	}
	both = a.ask(t, fixtureRequest{Action: "preview", ID: peerA}).Preview
	a.ask(t, fixtureRequest{Action: "confirm", ID: peerA, Token: both.Confirmation, Choices: map[string]exchange.Choice{"qa": exchange.Other}})
	for _, d := range []fixtureDevice{a, b} {
		if !d.ask(t, fixtureRequest{Action: "has-selected-api", Token: "qa-new-remote"}).CredentialMatches {
			t.Fatal("initiator-facing remote choice did not propagate to both sides")
		}
	}
}

func connectWriteFixtures(t *testing.T, ctx context.Context, a, b fixtureDevice) (string, string) {
	t.Helper()
	port := b.ask(t, fixtureRequest{Action: "status"}).Status.Port
	return connectWriteFixturesAt(t, ctx, a, b, port)
}

func connectWriteFixturesAt(t *testing.T, ctx context.Context, a, b fixtureDevice, port int) (string, string) {
	t.Helper()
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
	return onA.ID, onB.ID
}

func TestWriteReplayRejectsDifferentManifestAndKeepsVersions(t *testing.T) {
	a, b, peerA, _, _ := pairedPreviewFixtures(t, false)
	a.ask(t, fixtureRequest{Action: "edit"})
	preview := a.ask(t, fixtureRequest{Action: "preview", ID: peerA}).Preview
	a.ask(t, fixtureRequest{Action: "confirm", ID: peerA, Token: preview.Confirmation})
	beforeA := a.ask(t, fixtureRequest{Action: "clock"}).Clocks
	beforeB := b.ask(t, fixtureRequest{Action: "clock"}).Clocks
	if got := a.try(t, fixtureRequest{Action: "replay-commit", ID: peerA, Token: "corrupt"}).Error; got != database.ErrSyncRoundConflict.Error() {
		t.Fatalf("different manifest was accepted: %q", got)
	}
	for range 2 {
		response := a.ask(t, fixtureRequest{Action: "replay-commit", ID: peerA})
		if response.Write.Peer != database.RoundConfirmed || response.Write.ID != preview.Confirmation {
			t.Fatalf("could not replay the persisted receipt: %+v", response)
		}
	}
	if !reflect.DeepEqual(beforeA, a.ask(t, fixtureRequest{Action: "clock"}).Clocks) ||
		!reflect.DeepEqual(beforeB, b.ask(t, fixtureRequest{Action: "clock"}).Clocks) {
		t.Fatal("replay reapplied the batch")
	}
}

func TestWriteThreePairedPeersPreserveOriginalOperation(t *testing.T) {
	a, b, peerA, _, _ := pairedPreviewFixtures(t, false)
	a.ask(t, fixtureRequest{Action: "edit"})
	preview := a.ask(t, fixtureRequest{Action: "preview", ID: peerA}).Preview
	a.ask(t, fixtureRequest{Action: "confirm", ID: peerA, Token: preview.Confirmation})
	own := a.ask(t, fixtureRequest{Action: "clock"}).Clocks
	source := own.Sources[own.Version.Device]
	root := t.TempDir()
	if err := database.Open(root, true); err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(stop)
	c := startPreviewFixture(t, ctx, root)
	_, peerCB := connectWriteFixtures(t, ctx, b, c)
	preview = c.ask(t, fixtureRequest{Action: "preview", ID: peerCB}).Preview
	c.ask(t, fixtureRequest{Action: "confirm", ID: peerCB, Token: preview.Confirmation})
	forwarded := c.ask(t, fixtureRequest{Action: "clock"}).Clocks
	if !reflect.DeepEqual(forwarded.Sources[own.Version.Device], source) {
		t.Fatalf("forwarding lost the original operation or source position: %+v", forwarded.Sources[own.Version.Device])
	}
	peerCA, _ := connectWriteFixtures(t, ctx, c, a)
	direct := c.ask(t, fixtureRequest{Action: "preview", ID: peerCA}).Preview
	if direct.Local.ByType["notes"] != (Counts{}) || direct.Remote.ByType["notes"] != (Counts{}) {
		t.Fatalf("direct connection reapplied a forwarded note: %+v", direct)
	}
	c.ask(t, fixtureRequest{Action: "confirm", ID: peerCA, Token: direct.Confirmation})
	if checked := c.ask(t, fixtureRequest{Action: "clock"}).Clocks; checked.Version != forwarded.Version ||
		!reflect.DeepEqual(checked.Sources[own.Version.Device], source) {
		t.Fatal("direct confirmation changed the previously forwarded record")
	}
}

func TestWriteAssetDiskFailureDoesNotCommit(t *testing.T) {
	a, b, peer, _, _ := pairedPreviewFixtures(t, false)
	b.ask(t, fixtureRequest{Action: "reuse"})
	a.ask(t, fixtureRequest{Action: "block-asset-disk"})
	before := a.ask(t, fixtureRequest{Action: "clock"}).Clocks
	preview := a.ask(t, fixtureRequest{Action: "preview", ID: peer}).Preview
	request := fixtureRequest{Action: "confirm", ID: peer, Token: preview.Confirmation}
	if got := a.try(t, request).Error; got != errWriteAsset.Error() {
		t.Fatalf("blocked filesystem returned %q", got)
	}
	if after := a.ask(t, fixtureRequest{Action: "clock"}).Clocks; !reflect.DeepEqual(before, after) {
		t.Fatal("disk failure applied a record before its assets were ready")
	}
	a.ask(t, fixtureRequest{Action: "unblock-asset-disk"})
	if after := a.ask(t, request).Write; after.Local != database.RoundConfirmed || after.Peer != database.RoundConfirmed {
		t.Fatalf("disk failure blocked a later valid retry: %+v", after)
	}
}

func TestWriteResumesAfterResponderDiesDuringCommit(t *testing.T) {
	start := time.Now()
	signal := filepath.Join(t.TempDir(), "first-commit")
	a, b, peerA, peerB, _ := pairedPreviewFixtures(t, false, "HREADER_SYNC_QA_LOST_COMMIT="+signal, "HREADER_SYNC_QA_CUT_COMMIT=1")
	a.ask(t, fixtureRequest{Action: "edit"})
	preview := a.ask(t, fixtureRequest{Action: "preview", ID: peerA}).Preview
	first := a.try(t, fixtureRequest{Action: "confirm", ID: peerA, Token: preview.Confirmation})
	if first.Error == "" || first.Write.Peer != "" {
		t.Fatalf("the initiating device obtained a receipt despite the disconnect: %+v", first)
	}
	b.stop()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	b = startPreviewFixture(t, ctx, b.root)
	tick := time.NewTicker(30 * time.Millisecond)
	defer tick.Stop()
	for !a.ask(t, fixtureRequest{Action: "status"}).Status.Online[peerA] || !b.ask(t, fixtureRequest{Action: "status"}).Status.Online[peerB] {
		select {
		case <-ctx.Done():
			t.Fatal("paired processes did not reconnect")
		case <-tick.C:
		}
	}
	if got := b.ask(t, fixtureRequest{Action: "notes"}).Notes; got != 2 {
		t.Fatalf("killed process did not persist the committed note: %d", got)
	}
	recovered := a.ask(t, fixtureRequest{Action: "resume", ID: peerA})
	resume := recovered.Write
	if resume.ID != first.Write.ID || resume.Local != database.RoundConfirmed || resume.Peer != database.RoundConfirmed {
		t.Fatalf("did not recover the authorized round after process death: %+v", resume)
	}
	t.Logf("compare, disconnect, reconnect and finish in %s; interrupted confirm sent=%d received=%d; recovery sent=%d received=%d",
		time.Since(start), first.WriteTraffic.SentBytes, first.WriteTraffic.ReceivedBytes,
		recovered.WriteTraffic.SentBytes, recovered.WriteTraffic.ReceivedBytes)
}

func TestWriteChoicePartial(t *testing.T) {
	for _, tc := range []struct {
		choice exchange.Choice
		before bool
	}{{exchange.Local, false}, {exchange.Other, false}, {exchange.Other, true}} {
		t.Run(fmt.Sprintf("%s/beforePeerCommit=%t", tc.choice, tc.before), func(t *testing.T) {
			signal := filepath.Join(t.TempDir(), "interrupted")
			env := []string{"HREADER_SYNC_QA_LOST_COMMIT=" + signal}
			if tc.before {
				env = append(env, "HREADER_SYNC_QA_BEFORE_COMMIT=1")
			}
			a, b, pa, pb, _ := pairedPreviewFixtures(t, false, env...)
			a.ask(t, fixtureRequest{Action: "profile-api", Token: "test-a"})
			b.ask(t, fixtureRequest{Action: "profile-api", Token: "test-b"})
			p := a.ask(t, fixtureRequest{Action: "preview", ID: pa}).Preview
			first := a.try(t, fixtureRequest{Action: "confirm", ID: pa, Token: p.Confirmation, Choices: map[string]exchange.Choice{"qa": tc.choice}})
			if _, err := os.Stat(signal); err != nil || first.Error == "" || first.Write.Local != database.RoundCommitted {
				t.Fatalf("expected durable origin before peer receipt: %+v", first.Write)
			}
			a.ask(t, fixtureRequest{Action: "edit"})
			key := a.ask(t, fixtureRequest{Action: "pos", Token: "api:key:qa"}).Notes
			note := a.ask(t, fixtureRequest{Action: "pos", Token: peerTestBook + ":test-updated-note"}).Notes
			if note != key+1 {
				t.Fatalf("choice=%d note=%d", key, note)
			}
			caller, id := a, pa
			if tc.before {
				a, b = restartWriteFixtures(t, a, b, pa, pb)
				caller, id = b, pb
			}
			r := caller.ask(t, fixtureRequest{Action: "resume", ID: id}).Write
			if r.ID != first.Write.ID || r.Local != database.RoundConfirmed || r.Peer != database.RoundConfirmed {
				t.Fatal(r)
			}
			if got := b.ask(t, fixtureRequest{Action: "pos", Token: "api:key:qa"}).Notes; got != key {
				t.Fatalf("peer key seq %d want %d", got, key)
			}
			want := "test-a"
			if tc.choice == exchange.Other {
				want = "test-b"
			}
			for _, d := range []fixtureDevice{a, b} {
				if !d.ask(t, fixtureRequest{Action: "has-selected-api", Token: want}).CredentialMatches {
					t.Fatal("incorrect selected credential")
				}
			}
			for i, d := range []fixtureDevice{b, a} {
				id := []string{pb, pa}[i]
				next := d.ask(t, fixtureRequest{Action: "preview", ID: id}).Preview
				if i == 0 && next.Local.ByType["notes"].Added != 1 {
					t.Fatal("new write lost during recovery")
				}
				d.ask(t, fixtureRequest{Action: "confirm", ID: id, Token: next.Confirmation})
			}
			if b.ask(t, fixtureRequest{Action: "notes"}).Notes != 2 {
				t.Fatal("note did not converge")
			}
		})
	}
}

func TestWriteChatForkConvergence(t *testing.T) {
	a, b, pa, pb, _ := pairedPreviewFixtures(t, false)
	for i, d := range []fixtureDevice{a, b, a, b} {
		if i == 0 {
			a.ask(t, fixtureRequest{Action: "fork", Token: "left"})
			b.ask(t, fixtureRequest{Action: "fork", Token: "right"})
		}
		id := []string{pa, pb}[i%2]
		p := d.ask(t, fixtureRequest{Action: "preview", ID: id}).Preview
		t.Log(i, p.Diagnostics.Mode, p.Local.Branches, p.Remote.Branches, p.Diagnostics.BodyRecords)
		d.ask(t, fixtureRequest{Action: "confirm", ID: id, Token: p.Confirmation})
		for _, x := range []fixtureDevice{a, b} {
			if n := x.ask(t, fixtureRequest{Action: "details"}).Notes; n != 1 {
				t.Errorf("want one chat got %d", n)
			}
			if n := x.ask(t, fixtureRequest{Action: "shared-message-count"}).Notes; n != 7 {
				t.Errorf("want five common messages and two siblings, got %d", n)
			}
		}
	}
}

func TestWriteResponderDiskFailure(t *testing.T) {
	a, b, pa, _, _ := pairedPreviewFixtures(t, false)
	a.ask(t, fixtureRequest{Action: "reuse"})
	b.ask(t, fixtureRequest{Action: "block-asset-disk"})
	p := a.ask(t, fixtureRequest{Action: "preview", ID: pa}).Preview
	if got := a.try(t, fixtureRequest{Action: "confirm", ID: pa, Token: p.Confirmation}).Error; got != errWriteAsset.Error() {
		t.Fatal("expected asset error", got)
	}
	b.ask(t, fixtureRequest{Action: "unblock-asset-disk"})
	if got := a.try(t, fixtureRequest{Action: "resume", ID: pa}).Error; got != database.ErrPreviewStale.Error() {
		t.Fatal(got)
	}
	p = a.ask(t, fixtureRequest{Action: "preview", ID: pa}).Preview
	a.ask(t, fixtureRequest{Action: "confirm", ID: pa, Token: p.Confirmation})
}

func TestWriteRepeatedDiskFailures(t *testing.T) {
	a, b, pa, pb, _ := pairedPreviewFixtures(t, false)
	b.ask(t, fixtureRequest{Action: "reuse"})
	a.ask(t, fixtureRequest{Action: "block-asset-disk"})
	for i := range maxWritePreviews + 2 {
		p := a.ask(t, fixtureRequest{Action: "preview", ID: pa}).Preview
		r := a.try(t, fixtureRequest{Action: "confirm", ID: pa, Token: p.Confirmation})
		if r.Error != errWriteAsset.Error() {
			t.Fatal(i, r.Error)
		}
	}
	// A different pair must still be able to use the same service before
	// the original recipient's disk fault is fixed.
	root := t.TempDir()
	if err := database.Open(root, true); err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(stop)
	c := startPreviewFixture(t, ctx, root)
	_, cb := connectWriteFixtures(t, ctx, b, c)
	preview := c.ask(t, fixtureRequest{Action: "preview", ID: cb}).Preview
	other := c.ask(t, fixtureRequest{Action: "confirm", ID: cb, Token: preview.Confirmation}).Write
	if other.Local != database.RoundConfirmed || other.Peer != database.RoundConfirmed || other.AttachmentBytes != 4 {
		t.Fatalf("other pair blocked: %+v", other)
	}
	a.ask(t, fixtureRequest{Action: "unblock-asset-disk"})
	for i, d := range []fixtureDevice{a, b} {
		id := []string{pa, pb}[i]
		p := d.ask(t, fixtureRequest{Action: "preview", ID: id}).Preview
		r := d.try(t, fixtureRequest{Action: "confirm", ID: id, Token: p.Confirmation})
		if r.Error != "" {
			t.Errorf("direction %d retry after disk restored: %s", i, r.Error)
		}
	}
}

func TestWriteProgressAndDeletion(t *testing.T) {
	a, b, pa, pb, _ := pairedPreviewFixtures(t, false)
	for i, d := range []fixtureDevice{a, b, a} {
		id := []string{pa, pb}[i%2]
		if i == 1 {
			b.ask(t, fixtureRequest{Action: "del-review"})
		}
		page := []int{9, 2, 1}[i]
		d.ask(t, fixtureRequest{Action: "progress-review", Port: page})
		p := d.ask(t, fixtureRequest{Action: "preview", ID: id}).Preview
		d.ask(t, fixtureRequest{Action: "confirm", ID: id, Token: p.Confirmation})
		for _, x := range []fixtureDevice{a, b} {
			if n := x.ask(t, fixtureRequest{Action: "read-review"}).Notes; n != page {
				t.Errorf("want %d got %d", page, n)
			}
			if i > 0 && x.ask(t, fixtureRequest{Action: "notes"}).Notes != 0 {
				t.Fatal("deletion failed")
			}
		}
	}
}

func TestWriteProfileAliases(t *testing.T) { checkProfileConvergence(t, "beta") }

func TestWriteProfileSameID(t *testing.T) { checkProfileConvergence(t, "alpha") }
func checkProfileConvergence(t *testing.T, otherID string) {
	a, b, pa, pb, _ := pairedPreviewFixtures(t, false)
	a.ask(t, fixtureRequest{Action: "profile-api", ID: "alpha", Token: "test-a"})
	b.ask(t, fixtureRequest{Action: "profile-api", ID: otherID, Token: "test-b"})
	want := "test-a"
	for i := range 9 {
		if i == 6 {
			want = "changed"
			b.ask(t, fixtureRequest{Action: "profile-api", ID: otherID, Token: want})
		}
		d := []fixtureDevice{a, b}[i%2]
		id := []string{pa, pb}[i%2]
		p := d.ask(t, fixtureRequest{Action: "preview", ID: id}).Preview
		selections := map[string]exchange.Choice{}
		if i == 0 {
			for _, k := range p.ChoiceProfiles {
				selections[k] = exchange.Local
			}
		}
		beforeA := a.ask(t, fixtureRequest{Action: "clock"}).Clocks.Version.Sequence
		beforeB := b.ask(t, fixtureRequest{Action: "clock"}).Clocks.Version.Sequence
		t.Log(i, p.Diagnostics.Mode, p.Diagnostics.BodyRecords, p.Local.ByType["settings"], p.Remote.ByType["settings"], beforeA, beforeB)
		if (i >= 2 && i < 6 || i >= 8) && (p.Diagnostics.Mode != "增量核对" || p.Diagnostics.BodyRecords > 0) {
			t.Errorf("round %d not quiet", i)
		}
		d.ask(t, fixtureRequest{Action: "confirm", ID: id, Token: p.Confirmation, Choices: selections})
		if i != 0 && i != 6 && (beforeA != a.ask(t, fixtureRequest{Action: "clock"}).Clocks.Version.Sequence || beforeB != b.ask(t, fixtureRequest{Action: "clock"}).Clocks.Version.Sequence) {
			t.Fatal("unexpected business changes after convergence")
		}
		for _, x := range []fixtureDevice{a, b} {
			if !x.ask(t, fixtureRequest{Action: "has-selected-api", Token: want}).CredentialMatches {
				t.Fatal("mismatch")
			}
		}
	}
}

func restartWriteFixtures(t *testing.T, a, b fixtureDevice, peerA, peerB string) (fixtureDevice, fixtureDevice) {
	t.Helper()
	a.stop()
	b.stop()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	a = startPreviewFixture(t, ctx, a.root)
	b = startPreviewFixture(t, ctx, b.root)
	tick := time.NewTicker(30 * time.Millisecond)
	defer tick.Stop()
	for !a.ask(t, fixtureRequest{Action: "status"}).Status.Online[peerA] || !b.ask(t, fixtureRequest{Action: "status"}).Status.Online[peerB] {
		select {
		case <-ctx.Done():
			t.Fatal("paired processes did not reconnect")
		case <-tick.C:
		}
	}
	return a, b
}

func TestSharedReadingDefersOnlyProgress(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprint("restart=", restart), func(t *testing.T) {
			a, b, pa, pb, _ := pairedPreviewFixtures(t, false)
			a.ask(t, fixtureRequest{Action: "progress-review", Port: 5})
			time.Sleep(10 * time.Millisecond)
			b.ask(t, fixtureRequest{Action: "progress-review", Port: 20})
			ta := a.ask(t, fixtureRequest{Action: "begin-read"}).Write.ID
			tb := b.ask(t, fixtureRequest{Action: "begin-read"}).Write.ID
			a.ask(t, fixtureRequest{Action: "edit"})
			p := a.ask(t, fixtureRequest{Action: "preview", ID: pa}).Preview
			if p.Local.ByType["reading_progress"] != (Counts{}) || p.Remote.ByType["reading_progress"] != (Counts{}) || p.Remote.ByType["notes"].Added != 1 {
				t.Fatal("wrong preview during shared reading", p.Local, p.Remote)
			}
			a.ask(t, fixtureRequest{Action: "confirm", ID: pa, Token: p.Confirmation})
			if a.ask(t, fixtureRequest{Action: "read-review"}).Notes != 5 || b.ask(t, fixtureRequest{Action: "read-review"}).Notes != 20 || b.ask(t, fixtureRequest{Action: "notes"}).Notes != 2 {
				t.Fatal("progress overwritten or notes missing")
			}
			want := 5
			if restart {
				// No EndReading calls. Recover pending work solely from the receipt.
				a, b = restartWriteFixtures(t, a, b, pa, pb)
				want = 20
			} else {
				b.ask(t, fixtureRequest{Action: "end-read", Token: tb, Port: 20})
				time.Sleep(10 * time.Millisecond)
				a.ask(t, fixtureRequest{Action: "end-read", Token: ta, Port: 5})
			}
			p = b.ask(t, fixtureRequest{Action: "preview", ID: pb}).Preview
			b.ask(t, fixtureRequest{Action: "confirm", ID: pb, Token: p.Confirmation})
			for _, d := range []fixtureDevice{a, b} {
				if got := d.ask(t, fixtureRequest{Action: "read-review"}).Notes; got != want {
					t.Fatalf("progress %d want %d", got, want)
				}
			}
			if q := a.ask(t, fixtureRequest{Action: "preview", ID: pa}).Preview; q.Diagnostics.BodyRecords != 0 {
				t.Fatal("progress remained pending")
			}
		})
	}
}

func TestDefaultSyncRequiresCurrentConfirmation(t *testing.T) {
	a, b, pa, pb, _ := pairedPreviewFixtures(t, false)
	ctx, stop := context.WithTimeout(t.Context(), 15*time.Second)
	defer stop()
	cRoot, _ := makePreviewFixtureProfiles(t, false)
	c := startPreviewFixture(t, ctx, cRoot)
	pc, _ := connectWriteFixtures(t, ctx, a, c)
	preview := func() Preview { return a.ask(t, fixtureRequest{Action: "preview", ID: pa}).Preview }
	commit := func(p Preview, enable bool) fixtureRequest {
		return fixtureRequest{Action: "confirm", ID: pa, Token: p.Confirmation, EnableDefault: enable}
	}
	a.ask(t, commit(preview(), false))
	for _, action := range []string{"cancel-preview", "expire-preview"} {
		p := preview()
		if !p.DefaultSyncAvailable || p.Diagnostics.Mode != "增量核对" {
			t.Fatalf("existing baseline or opt-in missing: %+v", p.Diagnostics)
		}
		a.ask(t, fixtureRequest{Action: action, ID: pa, Token: p.Confirmation})
		if a.try(t, commit(p, true)).Error == "" {
			t.Fatalf("%s preview was accepted", action)
		}
		testDefaultStatus(t, a, pa, "off", "off")
	}
	a.ask(t, commit(preview(), true))
	testDefaultStatus(t, a, pa, "on", "on")
	testDefaultStatus(t, b, pb, "on", "on")
	testDefaultStatus(t, a, pc, "off", "off")
	a, b = restartWriteFixtures(t, a, b, pa, pb)
	a.ask(t, commit(preview(), false))
	testDefaultStatus(t, a, pa, "on", "on")
	testDefaultStatus(t, b, pb, "on", "on")
	t.Log("cancelled and expired previews stayed off, established baseline stayed incremental, ordinary confirmation and restart preserved only A/B")
}

func TestDefaultSyncLostReceiptAndOfflineClose(t *testing.T) {
	signal := filepath.Join(t.TempDir(), "last-confirm")
	a, b, pa, pb, _ := pairedPreviewFixtures(t, false, "HREADER_SYNC_QA_LOST_CONFIRM="+signal)
	p := a.ask(t, fixtureRequest{Action: "preview", ID: pa}).Preview
	req := fixtureRequest{Action: "confirm", ID: pa, Token: p.Confirmation, EnableDefault: true}
	if got := a.try(t, req); got.Error == "" || got.Write.Local != database.RoundCommitted {
		t.Fatalf("final receipt fault did not produce a partial acknowledgement: %+v", got.Write)
	}
	testDefaultStatus(t, a, pa, "off", "pending")
	testDefaultStatus(t, b, pb, "pending", "off")
	a, b = restartWriteFixtures(t, a, b, pa, pb)
	a.ask(t, fixtureRequest{Action: "resume", ID: pa})
	testDefaultStatus(t, a, pa, "on", "on")
	oldManifest := a.ask(t, fixtureRequest{Action: "default-stored-round", ID: pa}).Write.ID
	a.stop()
	b.ask(t, fixtureRequest{Action: "default-close", ID: pb})
	ctx, stop := context.WithTimeout(t.Context(), 15*time.Second)
	defer stop()
	a = startPreviewFixture(t, ctx, a.root)
	for !a.ask(t, fixtureRequest{Action: "status"}).Status.Online[pa] {
		select {
		case <-ctx.Done():
			t.Fatal("paired processes did not reconnect")
		case <-time.After(30 * time.Millisecond):
		}
	}
	a.ask(t, fixtureRequest{Action: "default-stale-state", ID: pa, Token: oldManifest})
	b.ask(t, fixtureRequest{Action: "default-sync", ID: pb})
	if result := a.try(t, fixtureRequest{Action: "default-queued", ID: pa, Token: oldManifest}); result.Error == "" || result.Notes != 0 {
		t.Fatal("queued preparation retained consent across close")
	}
	testDefaultStatus(t, a, pa, "off", "off")
	testDefaultStatus(t, b, pb, "off", "off")
	p = a.ask(t, fixtureRequest{Action: "preview", ID: pa}).Preview
	req.Token = p.Confirmation
	a.ask(t, req)
	testDefaultStatus(t, b, pb, "on", "on")
	newManifest := a.ask(t, fixtureRequest{Action: "default-permission", ID: pa}).Write.ID
	if oldManifest == newManifest || a.ask(t, fixtureRequest{Action: "default-queued", ID: pa, Token: newManifest}).Notes != 1 {
		t.Fatal("new confirmation did not grant a new preparation")
	}
	a.ask(t, fixtureRequest{Action: "unpair", ID: pa})
	if a.try(t, fixtureRequest{Action: "default-sync", ID: pa}).Error == "" {
		t.Fatal("revoked pair could still exchange settings")
	}
	b.try(t, fixtureRequest{Action: "unpair", ID: pb})
	pa, pb = connectWriteFixtures(t, ctx, a, b)
	testDefaultStatus(t, a, pa, "off", "off")
	testDefaultStatus(t, b, pb, "off", "off")
	t.Log("recoverable final receipt, offline close, old message, explicit re-enable and re-pair verified")
}

func testDefaultStatus(t *testing.T, d fixtureDevice, id, local, peer string) {
	t.Helper()
	got := d.ask(t, fixtureRequest{Action: "default-sync", ID: id}).DefaultSync
	for range 10 {
		if got.Peer != "unknown" {
			break
		}
		time.Sleep(20 * time.Millisecond)
		got = d.ask(t, fixtureRequest{Action: "default-sync", ID: id}).DefaultSync
	}
	if got != (DefaultSyncStatus{Local: local, Peer: peer}) {
		t.Fatalf("default status %+v, want %s/%s", got, local, peer)
	}
}

func TestAutomaticSyncDefersOnlyConflictingConfiguration(t *testing.T) {
	a, b, pa, pb, _ := pairedPreviewFixtures(t, false)
	a.ask(t, fixtureRequest{Action: "profile-api", ID: "qa", Token: "qa-shared-initial"})
	p := a.ask(t, fixtureRequest{Action: "preview", ID: pa}).Preview
	a.ask(t, fixtureRequest{Action: "confirm", ID: pa, Token: p.Confirmation, EnableDefault: true})
	a.ask(t, fixtureRequest{Action: "fill-to", Port: 99})
	a.ask(t, fixtureRequest{Action: "edit"})
	a.ask(t, fixtureRequest{Action: "api-edit", Signal: "key", Token: "qa-d2-secret-local"})
	a.ask(t, fixtureRequest{Action: "late-note", Token: "qa-d2-note-102"})
	b.ask(t, fixtureRequest{Action: "api-edit", Signal: "key", Token: "qa-d2-secret-remote"})
	a.ask(t, fixtureRequest{Action: "api-edit", Signal: "model"})
	a.ask(t, fixtureRequest{Action: "api-edit", Signal: "independent", Token: "qa-d2-secret-independent"})
	origin := a.ask(t, fixtureRequest{Action: "clock"}).Clocks.Version.Device
	partial := a.ask(t, fixtureRequest{Action: "auto", ID: pa}).Write
	if partial.Local != database.RoundConfirmed || partial.Peer != database.RoundConfirmed || partial.Pending != 1 {
		t.Fatalf("partial result did not complete both confirmations: %+v", partial)
	}
	unavailable := a.ask(t, fixtureRequest{Action: "read-pending-canceled", ID: pa, Token: partial.ID})
	if unavailable.DefaultSync.Local != "unknown" || !unavailable.DefaultSync.PendingUnknown {
		t.Fatal("failed status read reported a known setting or pending count")
	}
	if !unavailable.Write.PendingUnknown || unavailable.Write.ID != partial.ID || unavailable.Write.Local != database.RoundConfirmed || unavailable.Write.Peer != database.RoundConfirmed {
		t.Fatal("failed count must retain confirmation and mark pending unknown")
	}
	if retry := a.ask(t, fixtureRequest{Action: "default-sync", ID: pa}).DefaultSync; retry.PendingUnknown || retry.Pending != 1 {
		t.Fatalf("read-only retry lost pending conflict: %+v", retry)
	}
	for _, operation := range []int{100, 102} {
		if b.ask(t, fixtureRequest{Action: "note-origin", Token: origin, Port: operation}).Notes != 1 {
			t.Fatalf("source operation %d missing", operation)
		}
	}
	cursor := a.ask(t, fixtureRequest{Action: "cursor", ID: pa, Token: origin}).Cursor
	received := b.ask(t, fixtureRequest{Action: "cursor", ID: pb, Token: origin, Signal: "received"}).Cursor
	if cursor.Continuous != 100 || !reflect.DeepEqual(received, cursor) || len(cursor.Gaps) < 2 ||
		cursor.Gaps[0] != (database.SyncGap{From: 101, Through: 101, Reason: "configuration"}) ||
		cursor.Gaps[1] != (database.SyncGap{From: 102, Through: 102, Reason: "observed"}) {
		t.Fatalf("partial confirmed source range: %+v", cursor)
	}
	t.Logf("continuous through %d, retained ranges %+v", cursor.Continuous, cursor.Gaps)
	if got := b.ask(t, fixtureRequest{Action: "pending-evidence", ID: pb}).PendingRefs; got != 2 {
		t.Fatalf("expected credential and dependent selection refs, got %d", got)
	}
	if !b.ask(t, fixtureRequest{Action: "api-value", ID: "independent", Signal: "model1", Token: "qa-d2-secret-independent"}).CredentialMatches ||
		!b.ask(t, fixtureRequest{Action: "api-value", ID: "qa", Signal: "model1", Token: "qa-d2-secret-remote"}).CredentialMatches {
		t.Fatal("partial commit applied a dependent setting or failed to write the independent profile")
	}
	a, b = restartWriteFixtures(t, a, b, pa, pb)
	for range 2 {
		quiet := b.ask(t, fixtureRequest{Action: "auto", ID: pb}).Write
		if quiet.ID != "" || quiet.Pending != 1 {
			t.Fatalf("pending-only check opened another batch: %+v", quiet)
		}
	}
	a.ask(t, fixtureRequest{Action: "late-note", Token: "qa-d2-note-after-restart"})
	later := a.ask(t, fixtureRequest{Action: "auto", ID: pa}).Write
	if later.Local != database.RoundConfirmed || later.Pending != 1 ||
		b.ask(t, fixtureRequest{Action: "note-origin", Token: origin, Port: 106}).Notes != 1 {
		t.Fatalf("a later batch did not preserve the gap and apply the new note: %+v", later)
	}
	manual := b.ask(t, fixtureRequest{Action: "preview", ID: pb}).Preview
	if !slices.Equal(manual.ChoiceProfiles, []string{"qa"}) {
		t.Fatalf("pending conflict not available in manual preview: %v", manual.ChoiceProfiles)
	}
	if b.try(t, fixtureRequest{Action: "confirm", ID: pb, Token: manual.Confirmation}).Error == "" {
		t.Fatal("manual sync accepted unresolved conflict")
	}
	a.ask(t, fixtureRequest{Action: "api-edit", Signal: "key", Token: "qa-d2-secret-local-updated"})
	chosen := map[string]exchange.Choice{"qa": exchange.Other}
	if b.try(t, fixtureRequest{Action: "confirm", ID: pb, Token: manual.Confirmation, Choices: chosen}).Error == "" {
		t.Fatal("old conflict choice accepted after credential change")
	}
	manual = b.ask(t, fixtureRequest{Action: "preview", ID: pb}).Preview
	resolved := b.ask(t, fixtureRequest{Action: "confirm", ID: pb, Token: manual.Confirmation, Choices: chosen}).Write
	if resolved.Pending != 0 || resolved.Local != database.RoundConfirmed || resolved.Peer != database.RoundConfirmed {
		t.Fatalf("chosen configuration did not confirm: %+v", resolved)
	}
	for _, device := range []fixtureDevice{a, b} {
		if !device.ask(t, fixtureRequest{Action: "api-value", ID: "qa", Signal: "model2", Token: "qa-d2-secret-local-updated"}).CredentialMatches {
			t.Fatal("reverse choice did not propagate credential and dependent selection")
		}
	}
	if got := b.ask(t, fixtureRequest{Action: "cursor", ID: pb, Token: origin, Signal: "received"}).Cursor; got.Continuous <= 102 {
		t.Fatalf("resolved receipt retained gap after 100: %+v", got)
	}
	for _, operation := range []int{100, 102} {
		if b.ask(t, fixtureRequest{Action: "note-origin", Token: origin, Port: operation}).Notes != 1 {
			t.Fatalf("source operation %d reapplied", operation)
		}
	}
}

func TestAutomaticCloseAtPreparationAndCommit(t *testing.T) {
	for _, point := range []string{"write.ready", "write.commit"} {
		t.Run(point, func(t *testing.T) {
			signal := filepath.Join(t.TempDir(), "close")
			a, b, pa, pb, _ := pairedPreviewFixtures(t, false, "HREADER_SYNC_QA_AUTO_CLOSE="+point+"|"+signal)
			p := a.ask(t, fixtureRequest{Action: "preview", ID: pa}).Preview
			a.ask(t, fixtureRequest{Action: "confirm", ID: pa, Token: p.Confirmation, EnableDefault: true})
			if err := os.WriteFile(signal+".armed", nil, 0600); err != nil {
				t.Fatal(err)
			}
			a.ask(t, fixtureRequest{Action: "edit"})
			first := a.try(t, fixtureRequest{Action: "auto", ID: pa})
			if first.Error == "" {
				t.Fatal("fault did not interrupt automatic batch")
			}
			if _, err := os.Stat(signal); err != nil {
				t.Fatal(err)
			}
			n := b.ask(t, fixtureRequest{Action: "notes"}).Notes
			if point == "write.ready" {
				if n != 1 {
					t.Fatalf("prepared batch wrote after close: %d", n)
				}
				if a.try(t, fixtureRequest{Action: "resume", ID: pa}).Error == "" {
					t.Fatal("closed preparation resumed")
				}
			} else {
				if n != 2 {
					t.Fatalf("first commit lost its business result: %d", n)
				}
				b.ask(t, fixtureRequest{Action: "late-note", Token: "after-closed-automatic"})
				a, b = restartWriteFixtures(t, a, b, pa, pb)
				result := a.ask(t, fixtureRequest{Action: "resume", ID: pa}).Write
				if result.ID != first.Write.ID || result.Local != database.RoundConfirmed || result.Peer != database.RoundConfirmed {
					t.Fatalf("recovery did not finish the original batch: %+v", result)
				}
				if a.ask(t, fixtureRequest{Action: "notes"}).Notes != 2 || b.ask(t, fixtureRequest{Action: "notes"}).Notes != 3 {
					t.Fatal("closed recovery sent new data or replayed a committed record")
				}
			}
			testDefaultStatus(t, a, pa, "off", "off")
			if a.try(t, fixtureRequest{Action: "auto", ID: pa}).Error == "" {
				t.Fatal("closed pair allowed new automatic work")
			}
		})
	}
}

func TestAutomaticPendingChoiceRevalidatesEndpointAndRecovers(t *testing.T) {
	for _, choice := range []exchange.Choice{exchange.Local, exchange.Other} {
		t.Run(string(choice), func(t *testing.T) {
			signal := filepath.Join(t.TempDir(), "confirm")
			a, b, pa, pb, _ := pairedPreviewFixtures(t, false,
				"HREADER_SYNC_QA_LOST_CONFIRM="+signal, "HREADER_SYNC_QA_CONFIRM_ARMED=1")
			a.ask(t, fixtureRequest{Action: "save-api", Token: "qa-initial"})
			first := a.ask(t, fixtureRequest{Action: "preview", ID: pa}).Preview
			a.ask(t, fixtureRequest{Action: "confirm", ID: pa, Token: first.Confirmation, EnableDefault: true})
			a.ask(t, fixtureRequest{Action: "save-api", Token: "qa-d2-secret-local"})
			b.ask(t, fixtureRequest{Action: "save-api", Token: "qa-d2-secret-remote"})
			if partial := a.ask(t, fixtureRequest{Action: "auto", ID: pa}).Write; partial.Pending != 1 {
				t.Fatal("conflict did not become pending")
			}
			p := a.ask(t, fixtureRequest{Action: "preview", ID: pa}).Preview
			a.ask(t, fixtureRequest{Action: "move-api", Token: "qa-d2-secret-local"})
			req := fixtureRequest{Action: "confirm", ID: pa, Token: p.Confirmation, Choices: map[string]exchange.Choice{"qa": choice}}
			if a.try(t, req).Error == "" {
				t.Fatal("old choice remained usable after interface change")
			}
			p = a.ask(t, fixtureRequest{Action: "preview", ID: pa}).Preview
			if !slices.Equal(p.ChoiceProfiles, []string{"qa"}) {
				t.Fatal("pending choice disappeared after interface change")
			}
			req.Token = p.Confirmation
			if err := os.WriteFile(signal+".armed", nil, 0600); err != nil {
				t.Fatal(err)
			}
			bad := a.try(t, req)
			if bad.Error == "" || bad.Write.Local != database.RoundCommitted {
				t.Fatalf("fault did not interrupt confirmation: %+v", bad.Write)
			}
			if a.ask(t, fixtureRequest{Action: "default-sync", ID: pa}).DefaultSync.Pending != 1 {
				t.Fatal("initiator removed pending item before checking final receipt")
			}
			a, b = restartWriteFixtures(t, a, b, pa, pb)
			if resumed := b.try(t, fixtureRequest{Action: "resume", ID: pb}); resumed.Error == "" {
				t.Fatal("already confirmed side reported a second unconfirmed local batch")
			}
			if resumed := a.ask(t, fixtureRequest{Action: "resume", ID: pa}).Write; resumed.ID != bad.Write.ID || resumed.Pending != 0 {
				t.Fatalf("could not recover chosen interface: %+v", resumed)
			}
			want := "qa-d2-secret-local"
			if choice == exchange.Other {
				want = "qa-d2-secret-remote"
			}
			for _, d := range []fixtureDevice{a, b} {
				if !d.ask(t, fixtureRequest{Action: "has-selected-api", Token: want}).CredentialMatches {
					t.Fatal("choice rebound wrong credential")
				}
			}
			// The selection creates one extra origin operation after the fixed
			// comparison bound. Confirm its first pass, then verify silence.
			a.ask(t, fixtureRequest{Action: "auto", ID: pa})
			if quiet := b.ask(t, fixtureRequest{Action: "auto", ID: pb}).Write; quiet.Pending != 0 || quiet.ID != "" {
				t.Fatalf("resolved relationship did not return to an empty increment: %+v", quiet)
			}
		})
	}
}

func TestAutomaticPendingChoiceReloadsModelRoute(t *testing.T) {
	type modelRequest struct{ model, credential, path string }
	requests := make(chan modelRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct{ Model string }
		if json.NewDecoder(r.Body).Decode(&request) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		requests <- modelRequest{request.Model, r.Header.Get("Authorization"), r.URL.Path}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"synthetic answer"}}]}`)
	}))
	defer server.Close()
	a, b, pa, pb, _ := pairedPreviewFixtures(t, false, "HREADER_SYNC_QA_RUNTIME=1")
	profile := fixtureRequest{Action: "profile-api", ID: "qa", Token: "qa-shared-initial", Signal: server.URL + "/qa/v1"}
	a.ask(t, profile)
	p := a.ask(t, fixtureRequest{Action: "preview", ID: pa}).Preview
	a.ask(t, fixtureRequest{Action: "confirm", ID: pa, Token: p.Confirmation, EnableDefault: true})
	a.ask(t, fixtureRequest{Action: "api-edit", Signal: "key", Token: "qa-d2-secret-local"})
	b.ask(t, fixtureRequest{Action: "api-edit", Signal: "key", Token: "qa-d2-secret-remote"})
	b.ask(t, fixtureRequest{Action: "start-runtime"})
	if got := a.ask(t, fixtureRequest{Action: "auto", ID: pa}).Write.Pending; got != 1 {
		t.Fatal("expected one pending profile")
	}
	p = b.ask(t, fixtureRequest{Action: "preview", ID: pb}).Preview
	b.ask(t, fixtureRequest{Action: "confirm", ID: pb, Token: p.Confirmation, Choices: map[string]exchange.Choice{"qa": exchange.Other}})
	b.ask(t, fixtureRequest{Action: "ask-runtime"})
	select {
	case got := <-requests:
		if got != (modelRequest{"model1", "Bearer qa-d2-secret-local", "/qa/v1/chat/completions"}) {
			t.Fatal("model request used an incorrect credential or route")
		}
	case <-time.After(time.Second):
		t.Fatal("mock endpoint did not receive the model request")
	}
}

func TestDefaultSyncConcurrentRequests(t *testing.T) {
	for _, tc := range []struct {
		action, method string
		reverse        bool
	}{
		{"overlap-close", "write.ready", false}, {"overlap-close", "write.ready", true},
		{"overlap-preview", "defaultSync.state", false},
	} {
		t.Run(fmt.Sprintf("%s/reverse=%t", tc.action, tc.reverse), func(t *testing.T) {
			sig := filepath.Join(t.TempDir(), "reply")
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			t.Cleanup(cancel)
			rootA, rootB := makePreviewFixtureProfiles(t, false)
			a := startPreviewFixture(t, ctx, rootA)
			b := startPreviewFixture(t, ctx, rootB, "HREADER_SYNC_PAUSE_REPLY="+sig, "HREADER_SYNC_PAUSE_METHOD="+tc.method)
			var pa, pb string
			if tc.reverse {
				pb, pa = connectWriteFixtures(t, ctx, b, a)
			} else {
				pa, pb = connectWriteFixtures(t, ctx, a, b)
			}
			p := a.ask(t, fixtureRequest{Action: "preview", ID: pa}).Preview
			a.ask(t, fixtureRequest{Action: "confirm", ID: pa, Token: p.Confirmation, EnableDefault: true})
			a.ask(t, fixtureRequest{Action: "edit"})
			before := b.ask(t, fixtureRequest{Action: "notes"}).Notes
			if err := os.WriteFile(sig+".arm", nil, 0600); err != nil {
				t.Fatal(err)
			}
			result := a.ask(t, fixtureRequest{Action: tc.action, ID: pa, Token: sig})
			if got := b.ask(t, fixtureRequest{Action: "notes"}).Notes; got != before {
				t.Fatal("unexpected commit", got)
			}
			if tc.action == "overlap-preview" {
				if result.Preview.Confirmation == "" || result.Preview.Remote.ByType["notes"].Added != 1 {
					t.Fatal("manual preview lost change")
				}
				return
			}
			// Check propagation without an extra status RPC that could hide a lost close.
			deadline := time.Now().Add(3 * time.Second)
			for b.ask(t, fixtureRequest{Action: "default-stored-round", ID: pb}).Write.ID != "" {
				if time.Now().After(deadline) {
					t.Fatal("queued close notification not delivered")
				}
				time.Sleep(10 * time.Millisecond)
			}
			for _, pair := range []struct {
				d  fixtureDevice
				id string
			}{{a, pa}, {b, pb}} {
				testDefaultStatus(t, pair.d, pair.id, "off", "off")
				if pair.d.try(t, fixtureRequest{Action: "resume", ID: pair.id}).Error == "" {
					t.Fatal("retired preparation resumed")
				}
			}
			again := a.ask(t, fixtureRequest{Action: "preview", ID: pa}).Preview
			if again.Diagnostics.Mode != "增量核对" || again.Remote.ByType["notes"].Added != 1 {
				t.Fatal("close advanced cursor or invalidated baseline")
			}
		})
	}
}

func TestViewportSyncSamePageAndLegacyReplacement(t *testing.T) {
	a, b, pa, pb, _ := pairedPreviewFixtures(t, false)
	for i, raw := range []string{
		`{"fit":false,"width":1200,"ratio":1.5,"x":0.1,"y":0.3}`,
		`{"fit":true,"width":600,"ratio":1,"x":-0.03,"y":0.8}`,
		"",
	} {
		d, id := a, pa
		if i == 1 {
			d, id = b, pb
		}
		action := "viewport-write"
		if raw == "" {
			action = "progress-review"
		}
		d.ask(t, fixtureRequest{Action: action, Port: 4, Token: raw})
		p := d.ask(t, fixtureRequest{Action: "preview", ID: id}).Preview
		d.ask(t, fixtureRequest{Action: "confirm", ID: id, Token: p.Confirmation})
		for _, device := range []fixtureDevice{a, b} {
			got := device.ask(t, fixtureRequest{Action: "viewport-read"})
			var want, actual map[string]any
			if raw != "" {
				if err := json.Unmarshal([]byte(raw), &want); err != nil {
					t.Fatal(err)
				}
			}
			if got.Viewport != "" {
				if err := json.Unmarshal([]byte(got.Viewport), &actual); err != nil {
					t.Fatal(err)
				}
			}
			if got.Notes != 4 || !maps.Equal(want, actual) {
				t.Fatalf("round %d: page %d viewport %s want %s", i, got.Notes, got.Viewport, raw)
			}
		}
	}
}

func readFixtureAPI(t *testing.T, device fixtureDevice) config.APISettings {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(device.root, "data", "providers.json"))
	if err != nil {
		t.Fatal(err)
	}
	var api config.APISettings
	if err := json.Unmarshal(raw, &api); err != nil {
		t.Fatal(err)
	}
	return api
}

func syncFixtureAPI(t *testing.T, d fixtureDevice, id string) {
	t.Helper()
	p := d.ask(t, fixtureRequest{Action: "preview", ID: id}).Preview
	d.ask(t, fixtureRequest{Action: "confirm", ID: id, Token: p.Confirmation})
}

func TestModelPreferencesPairedDevices(t *testing.T) {
	ar, br := makePreviewFixtureProfiles(t, false)
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	t.Cleanup(cancel)
	a := startPreviewFixture(t, ctx, ar, "HREADER_SYNC_QA_RUNTIME=1")
	b := startPreviewFixture(t, ctx, br, "HREADER_SYNC_QA_RUNTIME=1")
	pa, pb := connectWriteFixtures(t, ctx, a, b)
	a.ask(t, fixtureRequest{Action: "profile-api", Token: "qa-only"})
	syncFixtureAPI(t, a, pa)
	for _, d := range []fixtureDevice{a, b} {
		d.ask(t, fixtureRequest{Action: "start-runtime"})
	}
	one := config.APISelection{ProfileID: "qa", Model: "model1", InputLimit: 32000, OutputLimit: 2048, ReasoningLevel: "high"}
	two := config.APISelection{ProfileID: "qa", Model: "model2", InputLimit: 16000, OutputLimit: 1024, ReasoningLevel: "low"}
	inline := config.APISelection{ProfileID: "qa", Model: "model1", InputLimit: 12000, OutputLimit: 512, ReasoningLevel: "medium"}
	a.ask(t, fixtureRequest{Action: "save-selection", Selections: chat.APISelections{Sidebar: one, Inline: inline}})
	b.ask(t, fixtureRequest{Action: "save-selection", Selections: chat.APISelections{Sidebar: two, Inline: readFixtureAPI(t, b).Inline}})
	syncFixtureAPI(t, a, pa)
	check := func(activeA, activeB config.APISelection) {
		t.Helper()
		want := map[string]config.APISelection{"sidebar/qa/model1": one, "sidebar/qa/model2": two, "inline/qa/model1": inline}
		for _, d := range []fixtureDevice{a, b} {
			api := readFixtureAPI(t, d)
			live := d.ask(t, fixtureRequest{Action: "model-preferences"}).ModelPreferences
			if !maps.Equal(live, want) {
				t.Fatalf("runtime preferences=%+v, want %+v", live, want)
			}
			if !maps.Equal(api.Preferences, want) || api.Inline != inline {
				t.Fatalf("preferences=%+v inline=%+v, want %+v", api.Preferences, api.Inline, want)
			}
		}
		if readFixtureAPI(t, a).Sidebar != activeA || readFixtureAPI(t, b).Sidebar != activeB {
			t.Fatal("unexpected active selections")
		}
	}
	check(one, two)
	two.OutputLimit = 3072
	two.ReasoningLevel = "off"
	b.ask(t, fixtureRequest{Action: "save-selection", Selections: chat.APISelections{Sidebar: two, Inline: inline}})
	syncFixtureAPI(t, b, pb)
	check(two, two)
	// Only B changed the active model settings, so A followed. Switch back on A.
	saved := readFixtureAPI(t, a).Preferences["sidebar/qa/model1"]
	a.ask(t, fixtureRequest{Action: "save-selection", Selections: chat.APISelections{Sidebar: saved, Inline: inline}})
	syncFixtureAPI(t, a, pa)
	check(one, one)
}

func TestModelPreferencesLegacyUpgrade(t *testing.T) {
	old := os.Getenv("HREADER_PREFERENCES_OLD_SYNC_TEST")
	if old == "" {
		t.Skip("requires previous syncer test binary")
	}
	ar, br := makePreviewFixtureProfiles(t, false)
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	t.Cleanup(cancel)
	a := startPreviewFixture(t, ctx, ar, "HREADER_SYNC_QA_RUNTIME=1")
	b := startBudgetPeer(t, ctx, br, old)
	pa, pb := connectWriteFixtures(t, ctx, a, b)
	a.ask(t, fixtureRequest{Action: "profile-api", Token: "qa-only"})
	a.ask(t, fixtureRequest{Action: "start-runtime"})
	one := config.APISelection{ProfileID: "qa", Model: "model1", InputLimit: 32000, OutputLimit: 2048, ReasoningLevel: "high"}
	a.ask(t, fixtureRequest{Action: "save-selection", Selections: chat.APISelections{Sidebar: one, Inline: readFixtureAPI(t, a).Inline}})
	syncFixtureAPI(t, a, pa)
	if api := readFixtureAPI(t, b); api.Sidebar != one || len(api.Preferences) != 0 {
		t.Fatalf("legacy selection=%+v preferences=%+v", api.Sidebar, api.Preferences)
	}
	b.ask(t, fixtureRequest{Action: "api-edit", Signal: "model"})
	syncFixtureAPI(t, b, pb)
	if api := readFixtureAPI(t, a); api.Sidebar.Model != "model2" || api.Preferences["sidebar/qa/model1"] != one {
		t.Fatalf("legacy write selection=%+v preferences=%+v", api.Sidebar, api.Preferences)
	}
	// Upgrade only the old peer, retaining its identity and the shared baseline.
	b.stop()
	b = startPreviewFixture(t, ctx, br)
	for !b.ask(t, fixtureRequest{Action: "status"}).Status.Online[pb] || !a.ask(t, fixtureRequest{Action: "status"}).Status.Online[pa] {
		select {
		case <-ctx.Done():
			t.Fatal("upgraded peer did not reconnect")
		case <-time.After(30 * time.Millisecond):
		}
	}
	syncFixtureAPI(t, a, pa)
	if api := readFixtureAPI(t, b); api.Preferences["sidebar/qa/model1"] != one {
		t.Fatalf("missing preference after upgrade: %+v", api.Preferences)
	}
}

func TestBilateralAccessFullSyncAndReauthorization(t *testing.T) {
	a, b, pa, pb, _ := pairedPreviewFixtures(t, false)
	grant := func(d fixtureDevice, id, mode string) {
		d.ask(t, fixtureRequest{Action: "grant", ID: id, Token: mode, EnableDefault: mode == "auto"})
	}
	grant(a, pa, "off")
	grant(b, pb, "auto")
	for _, action := range []string{"preview", "confirm", "resume", "default-permission"} {
		if result := a.try(t, fixtureRequest{Action: action, ID: pa}); result.Error == "" {
			t.Fatal("disabled", action)
		}
	}
	grant(a, pa, "manual")
	preview := func() Preview {
		until := time.Now().Add(8 * time.Second)
		for {
			got := a.try(t, fixtureRequest{Action: "preview", ID: pa})
			if got.Error == "" {
				return got.Preview
			}
			if time.Now().After(until) {
				t.Fatal(got.Error)
			}
			time.Sleep(30 * time.Millisecond)
		}
	}
	if p := preview(); p.DefaultSyncAvailable || p.Confirmation == "" {
		t.Fatal("manual only")
	}
	grant(a, pa, "auto")
	a.ask(t, fixtureRequest{Action: "save-scope", Token: "global-a"})
	b.ask(t, fixtureRequest{Action: "save-scope", Token: "global-b"})
	b.ask(t, fixtureRequest{Action: "save-scope", ID: peerTestBook, Token: "private-book"})
	b.ask(t, fixtureRequest{Action: "save-scope", Signal: "private-library", Token: "private-shelf"})
	a.ask(t, fixtureRequest{Action: "save-api", Token: "qa-key-left"})
	b.ask(t, fixtureRequest{Action: "save-api", Token: "qa-key-right"})
	p := preview()
	if !p.DefaultSyncAvailable || len(p.Local.KeyConflicts) != 1 {
		t.Fatal("expected first conflict preview")
	}
	testDefaultStatus(t, a, pa, "off", "off")
	req := fixtureRequest{Action: "confirm", ID: pa, Token: p.Confirmation, EnableDefault: true}
	if a.try(t, req).Error == "" {
		t.Fatal("accepted unresolved conflict")
	}
	req.Choices = map[string]exchange.Choice{"qa": exchange.Other}
	a.ask(t, req)
	testDefaultStatus(t, a, pa, "on", "on")
	b.ask(t, fixtureRequest{Action: "check-scope", Token: "global-a"})
	a.ask(t, fixtureRequest{Action: "check-scope", Token: "global-b"})
	a.ask(t, fixtureRequest{Action: "check-scope", ID: peerTestBook, Token: "private-book"})
	a.ask(t, fixtureRequest{Action: "check-scope", Signal: "private-library", Token: "private-shelf"})
	if !a.ask(t, fixtureRequest{Action: "has-selected-api", Token: "qa-key-right"}).CredentialMatches {
		t.Fatal("key selection failed")
	}
	a.ask(t, fixtureRequest{Action: "confirm", ID: pa, Token: preview().Confirmation, EnableDefault: true})
	grant(a, pa, "manual")
	if p := preview(); p.DefaultSyncAvailable {
		t.Fatal("default was reenabled")
	}
	if got := b.try(t, fixtureRequest{Action: "auto", ID: pb}); got.Error == "" {
		t.Fatal("peer ran automatic sync")
	}
	grant(a, pa, "auto")
	if p := preview(); !p.DefaultSyncAvailable {
		t.Fatal("fresh confirmation required after disabling")
	}
}
