package syncer

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"hreader/services/database"
	"hreader/services/exchange"
)

const testAutomationEnv = "HREADER_SYNC_QA_SCHEDULER=0s"

func openScheduledPair(t *testing.T, env ...string) (fixtureDevice, fixtureDevice, string, string) {
	t.Helper()
	ra, rb := makePreviewFixtureProfiles(t, false)
	ctx, stop := context.WithTimeout(t.Context(), 90*time.Second)
	t.Cleanup(stop)
	a := startPreviewFixture(t, ctx, ra, testAutomationEnv)
	b := startPreviewFixture(t, ctx, rb, append([]string{testAutomationEnv}, env...)...)
	pa, pb := connectWriteFixtures(t, ctx, a, b)
	return a, b, pa, pb
}

func scheduledPreview(t *testing.T, d fixtureDevice, id string) Preview {
	t.Helper()
	var view fixtureResponse
	eventuallyFixture(t, "manual preview without a competing reservation", func() bool {
		view = d.try(t, fixtureRequest{Action: "preview", ID: id})
		return view.Error == ""
	})
	return view.Preview
}

func enableScheduledPair(t *testing.T, a fixtureDevice, id string) Preview {
	t.Helper()
	p := a.ask(t, fixtureRequest{Action: "preview", ID: id}).Preview
	if !p.DefaultSyncAvailable {
		t.Fatal("fresh device pair cannot opt in")
	}
	res := a.ask(t, fixtureRequest{Action: "confirm", ID: id, Token: p.Confirmation, EnableDefault: true})
	if res.Write.Local != database.RoundConfirmed || res.Write.Peer != database.RoundConfirmed {
		t.Fatal("opt-in batch was not confirmed")
	}
	return p
}

func eventuallyFixture(t *testing.T, what string, check func() bool) {
	t.Helper()
	wait := time.NewTimer(12 * time.Second)
	defer wait.Stop()
	tick := time.NewTicker(35 * time.Millisecond)
	defer tick.Stop()
	for !check() {
		select {
		case <-wait.C:
			t.Fatalf("timed out waiting for %s", what)
		case <-tick.C:
		}
	}
}

func waitScheduledNotes(t *testing.T, d fixtureDevice, n int) {
	t.Helper()
	eventuallyFixture(t, "automatic note count", func() bool { return d.ask(t, fixtureRequest{Action: "notes"}).Notes == n })
}

func pullAutomatic(d fixtureDevice, t *testing.T) fixtureResponse {
	t.Helper()
	return d.ask(t, fixtureRequest{Action: "scheduler-evidence"})
}

// Establish the baseline by observation, rather than a fixed sleep. A race
// build can take longer to finish the independent work from a new pairing.
func waitQuietScheduledPair(t *testing.T, d fixtureDevice, peer string) {
	t.Helper()
	d.ask(t, fixtureRequest{Action: "scheduler-probe", Port: 150})
	eventuallyFixture(t, "peer's completed cursor-only check", func() bool {
		return slices.ContainsFunc(pullAutomatic(d, t).AutoTraces, func(trace fixtureAutoTrace) bool {
			if trace.Peer != peer {
				return false
			}
			t.Logf("cursor check reasons=%d mode=%q fallback=%q bodies=%d failed=%t completed=%t pending=%d", trace.Reasons, trace.Diagnostics.Mode, trace.Diagnostics.Fallback, trace.Diagnostics.BodyRecords, trace.Failed, trace.Result.ID != "", trace.Result.Pending)
			return !trace.Failed && trace.Result.ID == "" && trace.Diagnostics.Mode == "增量核对" && trace.Diagnostics.BodyRecords == 0
		})
	})
	d.ask(t, fixtureRequest{Action: "scheduler-probe", Port: 0})
}

func TestScheduledSyncFromCommitsAndPeriodicCursorCheck(t *testing.T) {
	a, b, pa, pb := openScheduledPair(t)
	first := enableScheduledPair(t, a, pa)
	t.Logf("first preview mode=%s bodies=%d bytes=%d/%d", first.Diagnostics.Mode, first.Diagnostics.BodyRecords, first.Diagnostics.SentBytes, first.Diagnostics.ReceivedBytes)
	var empty fixtureAutoTrace
	eventuallyFixture(t, "first incremental check", func() bool {
		for _, trace := range pullAutomatic(a, t).AutoTraces {
			if !trace.Failed && trace.Diagnostics.Mode == "增量核对" && trace.Result.ID == "" {
				empty = trace
				return true
			}
		}
		return false
	})
	if d := empty.Diagnostics; d.BodyRecords != 0 || d.LocalMetrics.Snapshots != 0 || d.RemoteMetrics.Snapshots != 0 {
		t.Fatalf("empty check accessed business snapshots: %+v", d)
	}
	eventuallyFixture(t, "peer first incremental check", func() bool {
		return slices.ContainsFunc(pullAutomatic(b, t).AutoTraces, func(trace fixtureAutoTrace) bool {
			return !trace.Failed && trace.Diagnostics.Mode == "增量核对" && trace.Result.ID == ""
		})
	})
	if len(pullAutomatic(a, t).AutoNotices) > 0 || len(pullAutomatic(b, t).AutoNotices) > 0 {
		t.Fatal("empty first check was noisy")
	}
	a.ask(t, fixtureRequest{Action: "edit"})
	waitScheduledNotes(t, b, 2)
	var found fixtureAutoTrace
	var notices []AutomaticNotice
	var sentBodies int
	eventuallyFixture(t, "one-note trace", func() bool {
		got := pullAutomatic(a, t)
		notices = append(notices, got.AutoNotices...)
		sentBodies += got.SentBodies
		for _, trace := range got.AutoTraces {
			if !trace.Failed && trace.Result.ID != "" {
				found = trace
				return true
			}
		}
		return false
	})
	if sentBodies+found.Diagnostics.BodyRecords != 1 || found.Result.AttachmentBytes != 0 || found.Reasons&(1<<contentCommitted) == 0 {
		t.Fatalf("wrong one-note transfer: %+v", found)
	}
	t.Logf("empty bodies=%d bytes=%d/%d, one note queue=%s bodies=%d bytes=%d/%d",
		empty.Diagnostics.BodyRecords, empty.Traffic.SentBytes, empty.Traffic.ReceivedBytes, found.Wait, sentBodies+found.Diagnostics.BodyRecords, found.Traffic.SentBytes, found.Traffic.ReceivedBytes)
	eventuallyFixture(t, "one automatic result notification", func() bool {
		notices = append(notices, pullAutomatic(a, t).AutoNotices...)
		return len(notices) == 1
	})
	a.ask(t, fixtureRequest{Action: "missed-note", Token: "missed-commit-notice"})
	time.Sleep(700 * time.Millisecond)
	if b.ask(t, fixtureRequest{Action: "notes"}).Notes != 2 {
		t.Fatal("silent fixture write unexpectedly sent an event")
	}
	b.ask(t, fixtureRequest{Action: "scheduler-probe", Port: 200})
	waitScheduledNotes(t, b, 3)
	var poll fixtureAutoTrace
	eventuallyFixture(t, "periodic cursor result", func() bool {
		for _, trace := range pullAutomatic(b, t).AutoTraces {
			if trace.Reasons == 1<<periodicCheck && !trace.Failed && trace.Diagnostics.BodyRecords == 1 {
				poll = trace
				return true
			}
		}
		return false
	})
	t.Logf("missed-event check bodies=%d bytes=%d/%d", poll.Diagnostics.BodyRecords, poll.Traffic.SentBytes, poll.Traffic.ReceivedBytes)
	b.ask(t, fixtureRequest{Action: "scheduler-probe", Port: 0})
	p := scheduledPreview(t, b, pb)
	if p.Diagnostics.BodyRecords != 0 || p.Diagnostics.LocalMetrics.Snapshots != 0 {
		t.Fatal("repeat comparison did not settle")
	}
}

func TestScheduledSyncWaitsForManualPreviewAndReconcilesBothDirections(t *testing.T) {
	a, b, pa, pb := openScheduledPair(t)
	enableScheduledPair(t, a, pa)
	p := scheduledPreview(t, a, pa)
	a.ask(t, fixtureRequest{Action: "edit"})
	b.ask(t, fixtureRequest{Action: "late-note", Token: "scheduled-from-b"})
	time.Sleep(900 * time.Millisecond)
	if a.ask(t, fixtureRequest{Action: "notes"}).Notes != 2 || b.ask(t, fixtureRequest{Action: "notes"}).Notes != 2 {
		t.Fatal("automatic write raced an open manual preview")
	}
	if result := a.try(t, fixtureRequest{Action: "confirm", ID: pa, Token: p.Confirmation}); result.Error == "" {
		t.Fatal("stale manual preview succeeded")
	}
	a.ask(t, fixtureRequest{Action: "cancel-preview", ID: pa, Token: p.Confirmation})
	waitScheduledNotes(t, a, 3)
	waitScheduledNotes(t, b, 3)
	origin := b.ask(t, fixtureRequest{Action: "clock"}).Clocks.Version.Device
	seq := b.ask(t, fixtureRequest{Action: "pos", Token: peerTestBook + ":scheduled-from-b"}).Notes
	if a.ask(t, fixtureRequest{Action: "note-origin", Token: origin, Port: seq}).Notes != 1 {
		t.Fatal("simultaneous triggers duplicated the source operation")
	}
	p = scheduledPreview(t, b, pb)
	if p.Diagnostics.BodyRecords != 0 {
		t.Fatal("bidirectional trigger did not converge")
	}
}

func TestScheduledSyncForwardsOnceAcrossThreeRelationships(t *testing.T) {
	a, b, pa, pb := openScheduledPair(t)
	enableScheduledPair(t, a, pa)
	root, _ := makePreviewFixtureProfiles(t, false)
	ctx, stop := context.WithTimeout(t.Context(), 60*time.Second)
	defer stop()
	c := startPreviewFixture(t, ctx, root, testAutomationEnv)
	pc, cb := connectWriteFixtures(t, ctx, b, c)
	enableScheduledPair(t, b, pc)
	// The newly created C profile may contribute versions while establishing
	// B/C. Drain those independent changes before measuring A's new origin.
	waitQuietScheduledPair(t, b, pc)
	waitQuietScheduledPair(t, b, pb)
	pullAutomatic(b, t)
	a.ask(t, fixtureRequest{Action: "edit"})
	waitScheduledNotes(t, c, 2)
	origin := a.ask(t, fixtureRequest{Action: "clock"}).Clocks.Version.Device
	seq := a.ask(t, fixtureRequest{Action: "pos", Token: peerTestBook + ":test-updated-note"}).Notes
	if b.ask(t, fixtureRequest{Action: "note-origin", Token: origin, Port: seq}).Notes != 1 || c.ask(t, fixtureRequest{Action: "note-origin", Token: origin, Port: seq}).Notes != 1 {
		t.Fatal("forwarding changed or duplicated the source operation")
	}
	eventuallyFixture(t, "B forwards A's source to C", func() bool {
		traces := pullAutomatic(b, t).AutoTraces
		return slices.ContainsFunc(traces, func(trace fixtureAutoTrace) bool {
			return trace.Peer == pc && trace.Reasons&(1<<contentCommitted) != 0 && trace.Result.Local == database.RoundConfirmed
		})
	})
	ac, ca := connectWriteFixtures(t, ctx, a, c)
	p := scheduledPreview(t, a, ac)
	if p.Local.ByType["notes"].Added+p.Remote.ByType["notes"].Added != 0 {
		t.Fatal("A/C direct path tried to replay forwarded source")
	}
	a.ask(t, fixtureRequest{Action: "confirm", ID: ac, Token: p.Confirmation})
	testDefaultStatus(t, a, ac, "off", "off")
	testDefaultStatus(t, c, ca, "off", "off")
	b.ask(t, fixtureRequest{Action: "default-close", ID: pb})
	b.ask(t, fixtureRequest{Action: "late-note", Token: "retained-bc"})
	waitScheduledNotes(t, c, 3)
	if a.ask(t, fixtureRequest{Action: "notes"}).Notes != 2 {
		t.Fatal("closing A/B leaked a later note")
	}
	testDefaultStatus(t, c, cb, "on", "on")
}

func TestScheduledSyncRecoversAfterLimitedConnectionLosesCommit(t *testing.T) {
	ra, rb := makePreviewFixtureProfiles(t, false)
	ctx, stop := context.WithTimeout(t.Context(), 80*time.Second)
	defer stop()
	signal := filepath.Join(t.TempDir(), "after-automatic-commit")
	a := startPreviewFixture(t, ctx, ra, testAutomationEnv)
	b := startPreviewFixture(t, ctx, rb, testAutomationEnv, "HREADER_SYNC_QA_LOST_COMMIT="+signal, "HREADER_SYNC_QA_COMMIT_ARMED=1", "HREADER_SYNC_QA_CUT_COMMIT=1")
	bPort := b.ask(t, fixtureRequest{Action: "status"}).Status.Port
	proxy := limitedScheduledProxy(t, bPort, 64<<10)
	pa, pb := connectWriteFixturesAt(t, ctx, a, b, proxy)
	enableScheduledPair(t, a, pa)
	waitQuietScheduledPair(t, a, pa)
	waitQuietScheduledPair(t, b, pb)
	pullAutomatic(a, t)
	if err := os.WriteFile(signal+".armed", nil, 0600); err != nil {
		t.Fatal(err)
	}
	a.ask(t, fixtureRequest{Action: "edit"})
	eventuallyFixture(t, "lost automatic commit", func() bool { _, err := os.Stat(signal); return err == nil })
	b.stop()
	eventuallyFixture(t, "A observes disconnect", func() bool { return !a.ask(t, fixtureRequest{Action: "status"}).Status.Online[pa] })
	var interrupted fixtureAutoTrace
	eventuallyFixture(t, "interrupted attempt with durable round ID", func() bool {
		got := pullAutomatic(a, t)
		if len(got.AutoNotices) > 0 {
			t.Fatal("disconnect announced completion")
		}
		for _, trace := range got.AutoTraces {
			if trace.Result.ID != "" && trace.Failed {
				interrupted = trace
				return true
			}
		}
		return false
	})
	if len(pullAutomatic(a, t).AutoNotices) > 0 {
		t.Fatal("disconnect announced completion")
	}
	b = startPreviewFixture(t, ctx, rb, testAutomationEnv)
	waitScheduledNotes(t, b, 2)
	var recovered fixtureAutoTrace
	eventuallyFixture(t, "same batch recovered automatically", func() bool {
		for _, d := range []fixtureDevice{a, b} {
			for _, trace := range pullAutomatic(d, t).AutoTraces {
				if !trace.Failed && trace.Result.ID == interrupted.Result.ID && trace.Result.Local == database.RoundConfirmed {
					recovered = trace
					return true
				}
			}
		}
		return false
	})
	a.ask(t, fixtureRequest{Action: "late-note", Token: "after-automatic-recovery"})
	waitScheduledNotes(t, b, 3)
	p := scheduledPreview(t, a, pa)
	if p.Diagnostics.BodyRecords != 0 || p.Diagnostics.LocalMetrics.Snapshots != 0 {
		t.Fatal("recovery did not reestablish a quiet increment")
	}
	a.ask(t, fixtureRequest{Action: "cancel-preview", ID: pa, Token: p.Confirmation})
	origin := a.ask(t, fixtureRequest{Action: "clock"}).Clocks.Version.Device
	seq := a.ask(t, fixtureRequest{Action: "pos", Token: peerTestBook + ":test-updated-note"}).Notes
	if b.ask(t, fixtureRequest{Action: "note-origin", Token: origin, Port: seq}).Notes != 1 {
		t.Fatal("recovery replayed the first write")
	}
	t.Logf("64 KiB/s interrupted bytes=%d/%d, same-receipt recovery bytes=%d/%d", interrupted.Traffic.SentBytes, interrupted.Traffic.ReceivedBytes, recovered.Traffic.SentBytes, recovered.Traffic.ReceivedBytes)
	testDefaultStatus(t, b, pb, "on", "on")
}

func limitedScheduledProxy(t *testing.T, port, bytesPerSecond int) int {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	target := fmt.Sprintf("127.0.0.1:%d", port)
	go func() {
		for {
			peer, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer peer.Close()
				upstream, err := net.DialTimeout("tcp4", target, time.Second)
				if err != nil {
					return
				}
				defer upstream.Close()
				copySlow := func(dst, src net.Conn) {
					buf := make([]byte, 4096)
					for {
						n, err := src.Read(buf)
						if n > 0 {
							time.Sleep(time.Second * time.Duration(n) / time.Duration(bytesPerSecond))
							if _, writeErr := dst.Write(buf[:n]); writeErr != nil {
								break
							}
						}
						if err != nil {
							break
						}
					}
					_ = dst.Close()
				}
				go copySlow(upstream, peer)
				copySlow(peer, upstream)
			}()
		}
	}()
	return listener.Addr().(*net.TCPAddr).Port
}

func TestScheduledSyncKeepsTheNextChangeOutsideTheInFlightBound(t *testing.T) {
	signal := filepath.Join(t.TempDir(), "confirm")
	a, b, pa, pb := openScheduledPair(t, "HREADER_SYNC_PAUSE_REPLY="+signal, "HREADER_SYNC_PAUSE_METHOD=write.confirm")
	enableScheduledPair(t, a, pa)
	waitQuietScheduledPair(t, a, pa)
	waitQuietScheduledPair(t, b, pb)
	if err := os.WriteFile(signal+".arm", nil, 0600); err != nil {
		t.Fatal(err)
	}
	a.ask(t, fixtureRequest{Action: "edit"})
	eventuallyFixture(t, "first commit waiting for its final receipt", func() bool { _, err := os.Stat(signal + ".waiting"); return err == nil })
	a.ask(t, fixtureRequest{Action: "late-note", Token: "next-automatic-bound"})
	if n := b.ask(t, fixtureRequest{Action: "notes"}).Notes; n != 2 {
		t.Fatalf("new edit crossed the upper bound: %d", n)
	}
	if err := os.WriteFile(signal+".done", nil, 0600); err != nil {
		t.Fatal(err)
	}
	waitScheduledNotes(t, b, 3)
	batches := map[string]bool{}
	eventuallyFixture(t, "two fixed-bound batches", func() bool {
		for _, d := range []fixtureDevice{a, b} {
			for _, trace := range pullAutomatic(d, t).AutoTraces {
				if !trace.Failed && trace.Result.ID != "" && trace.Result.Local == database.RoundConfirmed {
					batches[trace.Result.ID] = true
				}
			}
		}
		return len(batches) >= 2
	})
	scheduledPreview(t, b, pb)
}

func TestScheduledConflictMatchesManualAndFileChoice(t *testing.T) {
	a, b, pa, pb, _ := pairedPreviewFixtures(t, false)
	a.ask(t, fixtureRequest{Action: "profile-api", ID: "qa", Token: "qa-shared-initial"})
	enableScheduledPair(t, a, pa)
	a.ask(t, fixtureRequest{Action: "api-edit", Signal: "key", Token: "qa-d2-secret-local"})
	b.ask(t, fixtureRequest{Action: "api-edit", Signal: "key", Token: "qa-d2-secret-remote"})
	a.ask(t, fixtureRequest{Action: "edit"})
	b.ask(t, fixtureRequest{Action: "late-note", Token: "file-choice-b-note"})
	a.ask(t, fixtureRequest{Action: "fork-pin", Token: "qa-pin-a"})
	b.ask(t, fixtureRequest{Action: "fork-pin", Token: "qa-pin-b"})
	a.ask(t, fixtureRequest{Action: "inline-sample"})
	b.ask(t, fixtureRequest{Action: "reuse"})
	archives := t.TempDir()
	arA, arB := filepath.Join(archives, "a.hreader"), filepath.Join(archives, "b.hreader")
	a.ask(t, fixtureRequest{Action: "export-conflict", Token: arA})
	b.ask(t, fixtureRequest{Action: "export-conflict", Token: arB})
	root, _ := makePreviewFixtureProfiles(t, false)
	ctx, stop := context.WithTimeout(t.Context(), 60*time.Second)
	defer stop()
	file := startPreviewFixture(t, ctx, root)
	file.ask(t, fixtureRequest{Action: "import-conflict", Token: arA, Signal: "restore"})
	if preview := file.try(t, fixtureRequest{Action: "import-conflict", Token: arB, Signal: "merge"}); preview.Error == "" || preview.PendingRefs != 1 {
		t.Fatal("file import did not require one Key choice")
	}
	choice := map[string]exchange.Choice{"qa": exchange.Other}
	file.ask(t, fixtureRequest{Action: "import-conflict", Token: arB, Signal: "merge", Choices: choice})
	a.stop()
	b.stop()
	a = startPreviewFixture(t, ctx, a.root, testAutomationEnv)
	b = startPreviewFixture(t, ctx, b.root, testAutomationEnv)
	waitScheduledNotes(t, a, 3)
	waitScheduledNotes(t, b, 3)
	var notices []AutomaticNotice
	eventuallyFixture(t, "partial automatic notification", func() bool {
		notices = append(notices, pullAutomatic(a, t).AutoNotices...)
		return len(notices) > 0
	})
	if len(notices) != 1 || notices[0].Pending != 1 || notices[0].PendingUnknown {
		t.Fatalf("wrong partial notification: %+v", notices)
	}
	waitQuietScheduledPair(t, b, pb)
	// Let the preceding partial batch's combined notification be delivered
	// before checking that only-pending cursor checks stay silent.
	time.Sleep(2100 * time.Millisecond)
	pullAutomatic(b, t)
	aBefore := a.ask(t, fixtureRequest{Action: "clock"}).Clocks.Version
	bBefore := b.ask(t, fixtureRequest{Action: "clock"}).Clocks.Version
	b.ask(t, fixtureRequest{Action: "scheduler-probe", Port: 150})
	var quiet int
	eventuallyFixture(t, "two silent pending-only probes", func() bool {
		got := pullAutomatic(b, t)
		if len(got.AutoNotices) > 0 {
			t.Fatal("pending-only probe produced a new notification")
		}
		for _, trace := range got.AutoTraces {
			if !trace.Failed && trace.Result.ID == "" && trace.Diagnostics.Mode == "增量核对" && trace.Result.Pending == 1 {
				quiet++
			}
		}
		return quiet >= 2
	})
	b.ask(t, fixtureRequest{Action: "scheduler-probe", Port: 0})
	if a.ask(t, fixtureRequest{Action: "clock"}).Clocks.Version != aBefore ||
		b.ask(t, fixtureRequest{Action: "clock"}).Clocks.Version != bBefore {
		t.Fatal("pending-only probes derived another operation")
	}
	p := scheduledPreview(t, a, pa)
	if !slices.Equal(p.ChoiceProfiles, []string{"qa"}) {
		t.Fatal("manual preview omitted the same conflict")
	}
	if res := a.try(t, fixtureRequest{Action: "confirm", ID: pa, Token: p.Confirmation}); res.Error == "" {
		t.Fatal("manual sync accepted the unresolved conflict")
	}
	a.ask(t, fixtureRequest{Action: "confirm", ID: pa, Token: p.Confirmation, Choices: choice})
	want := fixtureBusiness{Sessions: 4, Pins: 2, LinkedPins: 2, Inline: 1, Assets: 1}
	for _, device := range []fixtureDevice{a, b, file} {
		if got := device.ask(t, fixtureRequest{Action: "business"}).Business; got != want {
			t.Fatalf("file or network branch, pin, inline, or attachment result: %+v", got)
		}
		if device.ask(t, fixtureRequest{Action: "notes"}).Notes != 3 ||
			!device.ask(t, fixtureRequest{Action: "api-value", ID: "qa", Signal: "model1", Token: "qa-d2-secret-remote"}).CredentialMatches {
			t.Fatal("file and network results diverged for the same selected sample")
		}
	}
	testDefaultStatus(t, b, pb, "on", "on")
}

func TestScheduledReadingExitSmallerPageAfterRestart(t *testing.T) {
	a, b, pa, pb := openScheduledPair(t, "HREADER_SYNC_QA_READING_EXIT=1")
	enableScheduledPair(t, a, pa)
	ta := a.ask(t, fixtureRequest{Action: "begin-read"}).Write.ID
	tb := b.ask(t, fixtureRequest{Action: "begin-read"}).Write.ID
	b.ask(t, fixtureRequest{Action: "track-read", Token: tb, Port: 3})
	a.ask(t, fixtureRequest{Action: "end-read", Token: ta, Port: 7})
	// Receiving the page precedes the final receipt. U02 closes B only
	// after the previous automatic round has been confirmed by both sides.
	eventuallyFixture(t, "A's earlier exit confirmed", func() bool {
		for _, device := range []fixtureDevice{a, b} {
			for _, trace := range pullAutomatic(device, t).AutoTraces {
				if !trace.Failed && trace.Result.Local == database.RoundConfirmed &&
					trace.Result.Peer == database.RoundConfirmed {
					result := b.try(t, fixtureRequest{Action: "read-review"})
					if result.Error == "" && result.Notes == 7 {
						return true
					}
				}
			}
		}
		return false
	})
	b.stop()
	eventuallyFixture(t, "B disconnected", func() bool {
		return !a.ask(t, fixtureRequest{Action: "status"}).Status.Online[pa]
	})
	ctx, stop := context.WithTimeout(t.Context(), 40*time.Second)
	defer stop()
	b = startPreviewFixture(t, ctx, b.root, testAutomationEnv)
	eventuallyFixture(t, "B's later exit synced on reconnect", func() bool {
		return b.ask(t, fixtureRequest{Action: "status"}).Status.Online[pb] &&
			a.ask(t, fixtureRequest{Action: "read-review"}).Notes == 3 &&
			b.ask(t, fixtureRequest{Action: "read-review"}).Notes == 3
	})
}

func TestScheduledReadingExitCommitsLatestFinalPage(t *testing.T) {
	a, b, pa, pb := openScheduledPair(t)
	enableScheduledPair(t, a, pa)
	ta := a.ask(t, fixtureRequest{Action: "begin-read"}).Write.ID
	tb := b.ask(t, fixtureRequest{Action: "begin-read"}).Write.ID
	a.ask(t, fixtureRequest{Action: "progress-review", Port: 5})
	b.ask(t, fixtureRequest{Action: "progress-review", Port: 20})
	time.Sleep(850 * time.Millisecond)
	if a.ask(t, fixtureRequest{Action: "read-review"}).Notes != 5 || b.ask(t, fixtureRequest{Action: "read-review"}).Notes != 20 {
		t.Fatal("automatic sync changed the active readers' separate pages")
	}
	a.ask(t, fixtureRequest{Action: "end-read", Token: ta, Port: 5})
	time.Sleep(10 * time.Millisecond)
	b.ask(t, fixtureRequest{Action: "end-read", Token: tb, Port: 20})
	eventuallyFixture(t, "final reading progress", func() bool {
		return a.ask(t, fixtureRequest{Action: "read-review"}).Notes == 20 &&
			b.ask(t, fixtureRequest{Action: "read-review"}).Notes == 20
	})
	var triggered bool
	for _, d := range []fixtureDevice{a, b} {
		for _, trace := range pullAutomatic(d, t).AutoTraces {
			if trace.Reasons&(1<<readingClosed) != 0 {
				triggered = true
			}
		}
	}
	if !triggered {
		eventuallyFixture(t, "reading-close trigger", func() bool {
			for _, d := range []fixtureDevice{a, b} {
				for _, trace := range pullAutomatic(d, t).AutoTraces {
					if trace.Reasons&(1<<readingClosed) != 0 {
						return true
					}
				}
			}
			return false
		})
	}
	p := scheduledPreview(t, b, pb)
	b.ask(t, fixtureRequest{Action: "cancel-preview", ID: pb, Token: p.Confirmation})
}

func TestScheduledSyncLeavesUncommittedManualOptInToUserAfterClose(t *testing.T) {
	signal := filepath.Join(t.TempDir(), "before-opt-in-write")
	a, b, pa, pb, _ := pairedPreviewFixtures(t, false,
		"HREADER_SYNC_QA_LOST_COMMIT="+signal, "HREADER_SYNC_QA_BEFORE_COMMIT=1")
	a.ask(t, fixtureRequest{Action: "edit"})
	p := scheduledPreview(t, a, pa)
	failed := a.try(t, fixtureRequest{Action: "confirm", ID: pa, Token: p.Confirmation, EnableDefault: true})
	if failed.Error == "" || failed.Write.Local != database.RoundPrepared {
		t.Fatal("expected an opt-in staged on both devices without a commit")
	}
	a.ask(t, fixtureRequest{Action: "default-close", ID: pa})
	a.stop()
	b.stop()
	ctx, stop := context.WithTimeout(t.Context(), 50*time.Second)
	defer stop()
	a = startPreviewFixture(t, ctx, a.root, testAutomationEnv)
	b = startPreviewFixture(t, ctx, b.root, testAutomationEnv)
	for _, side := range []struct {
		d    fixtureDevice
		peer string
	}{
		{a, pa}, {b, pb},
	} {
		eventuallyFixture(t, "closed device's reconnect check", func() bool {
			return slices.ContainsFunc(pullAutomatic(side.d, t).AutoTraces, func(trace fixtureAutoTrace) bool {
				if trace.Peer != side.peer || trace.Failed {
					return false
				}
				if trace.Result.ID != "" {
					t.Fatal("startup automatically resumed an uncommitted manual opt-in after close")
				}
				return true
			})
		})
	}
	if b.ask(t, fixtureRequest{Action: "notes"}).Notes != 1 {
		t.Fatal("closed opt-in published a note in the background")
	}
	result := a.ask(t, fixtureRequest{Action: "resume", ID: pa}).Write
	if result.ID != failed.Write.ID || result.Local != database.RoundConfirmed {
		t.Fatal("explicit manual continuation is unavailable")
	}
	waitScheduledNotes(t, b, 2)
	testDefaultStatus(t, a, pa, "off", "off")
}

func TestScheduledReconnectReleasesManualPreview(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		t.Run(fmt.Sprintf("reverse=%t", reverse), func(t *testing.T) { checkReconnectedPreview(t, reverse) })
	}
}

func checkReconnectedPreview(t *testing.T, reverse bool) {
	a, b, pa, pb := openScheduledPair(t)
	enableScheduledPair(t, a, pa)
	waitQuietScheduledPair(t, a, pa)
	waitQuietScheduledPair(t, b, pb)
	if reverse {
		a, b, pa, pb = b, a, pb, pa
	}
	p := scheduledPreview(t, a, pa)
	if p.Confirmation == "" {
		t.Fatal("no manual preview")
	}
	b.stop()
	eventuallyFixture(t, "disconnect", func() bool { return !a.ask(t, fixtureRequest{Action: "status"}).Status.Online[pa] })
	ctx, stop := context.WithTimeout(t.Context(), 40*time.Second)
	defer stop()
	b = startPreviewFixture(t, ctx, b.root, testAutomationEnv)
	eventuallyFixture(t, "reconnect", func() bool {
		return a.ask(t, fixtureRequest{Action: "status"}).Status.Online[pa] && b.ask(t, fixtureRequest{Action: "status"}).Status.Online[pb]
	})
	waitQuietScheduledPair(t, a, pa)
	waitQuietScheduledPair(t, b, pb)
	a.ask(t, fixtureRequest{Action: "edit"})
	waitScheduledNotes(t, b, 2)
	fresh := scheduledPreview(t, a, pa)
	a.ask(t, fixtureRequest{Action: "cancel-preview", ID: pa, Token: p.Confirmation})
	if a.try(t, fixtureRequest{Action: "confirm", ID: pa, Token: p.Confirmation}).Error == "" {
		t.Fatal("confirmed a disconnected preview")
	}
	a.ask(t, fixtureRequest{Action: "confirm", ID: pa, Token: fresh.Confirmation})
}

func TestScheduledAnswerDefersOnlyLinkedRecords(t *testing.T) {
	for _, side := range []string{"receiver", "sender", "late receiver", "late sender"} {
		t.Run(side, func(t *testing.T) {
			signal := filepath.Join(t.TempDir(), "ready")
			a, b, pa, pb := openScheduledPair(t, "HREADER_SYNC_PAUSE_REPLY="+signal, "HREADER_SYNC_PAUSE_METHOD=write.ready")
			enableScheduledPair(t, a, pa)
			waitQuietScheduledPair(t, a, pa)
			waitQuietScheduledPair(t, b, pb)
			holder := b
			if side == "sender" || side == "late sender" {
				holder = a
			}
			messages := func() int { return b.ask(t, fixtureRequest{Action: "shared-message-count"}).Notes }
			beforeMessages := messages()
			before := b.ask(t, fixtureRequest{Action: "business"}).Business
			late := side == "late sender" || side == "late receiver"
			if late {
				if err := os.WriteFile(signal+".arm", nil, 0600); err != nil {
					t.Fatal(err)
				}
			} else {
				holder.ask(t, fixtureRequest{Action: "start-answer"})
			}
			a.ask(t, fixtureRequest{Action: "fork-pin", Token: "during-answer"})
			a.ask(t, fixtureRequest{Action: "edit"})
			if late {
				eventuallyFixture(t, "pause at ready", func() bool { _, err := os.Stat(signal + ".waiting"); return err == nil })
				holder.ask(t, fixtureRequest{Action: "start-answer"})
				if err := os.WriteFile(signal+".done", nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			waitScheduledNotes(t, b, 2)
			if got := b.ask(t, fixtureRequest{Action: "business"}).Business; got != before {
				t.Fatalf("linked data arrived during answer: %+v -> %+v", before, got)
			}
			origin := a.ask(t, fixtureRequest{Action: "clock"}).Clocks.Version.Device
			cursor := func() database.SyncCursor {
				return a.ask(t, fixtureRequest{Action: "cursor", ID: pa, Token: origin}).Cursor
			}
			deferred := func() bool {
				return slices.ContainsFunc(cursor().Gaps, func(g database.SyncGap) bool { return g.Reason == "session" })
			}
			eventuallyFixture(t, "unacknowledged session", deferred)
			if messages() != beforeMessages {
				t.Fatal("received messages while answer was active")
			}
			if side == "late receiver" {
				// A saved divergent answer should form exactly one branch.
				holder.ask(t, fixtureRequest{Action: "fork-pin", Token: "answer-completed"})
			}
			// For cancellation, release alone must wake the pair.
			holder.ask(t, fixtureRequest{Action: "end-answer"})
			eventuallyFixture(t, "deferred pin and closed cursor gap", func() bool {
				got := b.ask(t, fixtureRequest{Action: "business"}).Business
				if side == "late receiver" {
					return got.Sessions == before.Sessions && messages() == beforeMessages+2 && got.Pins == before.Pins+2 && got.LinkedPins == 2 && !deferred()
				}
				return got.Pins == before.Pins+1 && messages() == beforeMessages+1 && !deferred()
			})
			waitQuietScheduledPair(t, a, pa)
			waitQuietScheduledPair(t, b, pb)
		})
	}
}
