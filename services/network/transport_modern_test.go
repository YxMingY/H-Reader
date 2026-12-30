package network

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func echoModern(_ context.Context, _ []byte, _ string, input json.RawMessage) (any, error) {
	return input, nil
}

func dialTestPair(t *testing.T, a, b *Manager, port int) (*Channel, *Channel) {
	t.Helper()
	if err := a.ConnectManual("127.0.0.1", port); err != nil {
		t.Fatal(err)
	}
	x, y := pending(t, a), pending(t, b)
	if err := a.Decide(x.Token, true, []string{"qa", "new"}, true, true); err != nil {
		t.Fatal(err)
	}
	if err := b.Decide(y.Token, true, []string{"qa", "new"}, true, true); err != nil {
		t.Fatal(err)
	}
	await(t, a, func() bool { return a.online[b.id] != nil })
	await(t, b, func() bool { return b.online[a.id] != nil })
	left, err := a.PreviewChannel(b.id)
	if err != nil {
		t.Fatal(err)
	}
	right, err := b.PreviewChannel(a.id)
	if err != nil {
		t.Fatal(err)
	}
	return left, right
}

func testPreviewProxy(t *testing.T, dest int, limit bool) (int, *atomic.Bool) {
	t.Helper()
	proxy, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = proxy.Close() })
	var stall atomic.Bool
	go func() {
		client, err := proxy.AcceptTCP()
		if err != nil {
			return
		}
		defer client.Close()
		server, err := net.DialTCP("tcp4", nil, &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: dest})
		if err != nil {
			return
		}
		defer server.Close()
		forward := func(dst, src *net.TCPConn) {
			defer dst.Close()
			buf := make([]byte, 4096)
			for {
				n, err := src.Read(buf)
				if err != nil {
					return
				}
				for stall.Load() {
					select {
					case <-t.Context().Done():
						return
					case <-time.After(25 * time.Millisecond):
					}
				}
				if limit {
					time.Sleep(time.Second * time.Duration(n) / (64 << 10))
				}
				if _, err := dst.Write(buf[:n]); err != nil {
					return
				}
			}
		}
		go forward(client, server)
		forward(server, client)
	}()
	return proxy.Addr().(*net.TCPAddr).Port, &stall
}

func waitNetworkCondition(t *testing.T, ctx context.Context, condition func() bool) {
	t.Helper()
	timer := time.NewTicker(5 * time.Millisecond)
	defer timer.Stop()
	for !condition() {
		select {
		case <-timer.C:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func assertSamePair(t *testing.T, a, b *Manager, left, right *Channel) {
	t.Helper()
	first, err := a.PreviewChannel(b.id)
	if err != nil || first != left || left.ctx.Err() != nil {
		t.Fatalf("initiator channel replaced, err=%v, context=%v", err, left.ctx.Err())
	}
	second, err := b.PreviewChannel(a.id)
	if err != nil || second != right || right.ctx.Err() != nil {
		t.Fatalf("responder channel replaced, err=%v, context=%v", err, right.ctx.Err())
	}
}

func retryPreviewCall(t *testing.T, ctx context.Context, ch *Channel) {
	t.Helper()
	end, err := ch.BeginComparison(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer end()
	var answer string
	if err := ch.Call(ctx, "echo", "new retry", &answer); err != nil || answer != "new retry" {
		t.Fatal(answer, err)
	}
}

func TestModernPreviewCancellationOnLimitedProxy(t *testing.T) {
	if os.Getenv("HREADER_SLOW_TEST") != "1" {
		t.Skip("set HREADER_SLOW_TEST=1 for bidirectional 64 KiB/s proxy")
	}
	payload := strings.Repeat("x", 5*modernChunk+modernChunk/2)
	handler := func(ctx context.Context, secret []byte, method string, input json.RawMessage) (any, error) {
		if method == "download" {
			return payload, nil
		}
		return echoModern(ctx, secret, method, input)
	}
	a, b := instance(t, "", handler), instance(t, "", handler)
	port, _ := testPreviewProxy(t, b.port, true)
	left, right := dialTestPair(t, a, b, port)
	ctx, finish := context.WithTimeout(t.Context(), 60*time.Second)
	defer finish()

	for i, pair := range [][2]*Channel{{left, right}, {right, left}} {
		for _, direction := range []string{"upload", "download"} {
			for _, point := range []struct {
				name   string
				chunks int
			}{{"first", 0}, {"middle", 2}, {"last", 5}} {
				t.Run(fmt.Sprintf("side%d/%s/%s", i, direction, point.name), func(t *testing.T) {
					caller, peer := pair[0], pair[1]
					callCtx, cancel := context.WithCancel(ctx)
					defer cancel()
					end, err := caller.BeginComparison(callCtx)
					if err != nil {
						t.Fatal(err)
					}
					before, receiver := peer.TransferStats(), peer
					sender := caller
					var input any = payload
					if direction == "download" {
						sender, receiver = receiver, sender
						before = receiver.TransferStats()
						input = nil
					}
					sent := sender.TransferStats().SentBytes
					done := make(chan error, 1)
					go func() {
						var result string
						done <- caller.Call(callCtx, direction, input, &result)
						end()
					}()
					waitNetworkCondition(t, ctx, func() bool {
						reached := receiver.TransferStats().ReceivedBytes - before.ReceivedBytes
						return reached >= uint64(point.chunks*modernChunk+1) &&
							sender.TransferStats().SentBytes-sent >= uint64((point.chunks+1)*chunkHeader+point.chunks*modernChunk+modernChunk/2)
					})
					cancel()
					select {
					case err := <-done:
						if !errors.Is(err, context.Canceled) {
							t.Fatalf("cancel after %d received bytes: %v", receiver.TransferStats().ReceivedBytes-before.ReceivedBytes, err)
						}
					case <-ctx.Done():
						t.Fatal(ctx.Err())
					}
					retryPreviewCall(t, ctx, caller)
					assertSamePair(t, a, b, left, right)
				})
			}
			t.Run(fmt.Sprintf("side%d/%s/between-pages", i, direction), func(t *testing.T) {
				caller := pair[0]
				callCtx, cancel := context.WithCancel(ctx)
				defer cancel()
				end, err := caller.BeginComparison(callCtx)
				if err != nil {
					t.Fatal(err)
				}
				var page int
				if err := caller.Call(callCtx, "page", 1, &page); err != nil || page != 1 {
					t.Fatal(page, err)
				}
				cancel()
				go end()
				retryPreviewCall(t, ctx, caller)
				assertSamePair(t, a, b, left, right)
			})
		}
	}
}

func TestModernPreviewIgnoresCanceledTaskFrames(t *testing.T) {
	started := make(chan struct{}, 1)
	ended := make(chan struct{}, 1)
	handler := func(ctx context.Context, secret []byte, method string, body json.RawMessage) (any, error) {
		if method == "wait" {
			started <- struct{}{}
			<-ctx.Done()
			ended <- struct{}{}
			return nil, ctx.Err()
		}
		return echoModern(ctx, secret, method, body)
	}
	a, b := instance(t, "", handler), instance(t, "", handler)
	left, right := dialTestPair(t, a, b, b.port)
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	for i := range 10 {
		call, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() {
			var out any
			done <- left.Call(call, "wait", i, &out)
		}()
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		select {
		case <-ended:
		default:
			t.Fatal("cancellation acknowledged before handler cleanup")
		}
		left.mu.Lock()
		id := left.next
		left.mu.Unlock()
		if err := left.sendModernEnvelope(frame{Kind: "cancel", ID: id}); err != nil {
			t.Fatal(err)
		}
		late := make([]byte, chunkHeader+1)
		late[0] = requestData
		binary.BigEndian.PutUint64(late[1:], id)
		if err := left.sendModernPart(websocket.MessageBinary, "", late); err != nil {
			t.Fatal(err)
		}
		late[0] = replyData
		if err := right.sendModernPart(websocket.MessageBinary, "", late); err != nil {
			t.Fatal(err)
		}
		retryPreviewCall(t, ctx, left)
	}
	assertSamePair(t, a, b, left, right)
}

func TestPreviewV2FallbackBidirectional(t *testing.T) {
	a, b := instance(t, "", echoModern), instance(t, "", echoModern)
	b.Lock()
	b.previewMax = 2
	b.Unlock()
	left, right := dialTestPair(t, a, b, b.port)
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	for _, ch := range []*Channel{left, right} {
		if ch.PreviewVersion() != 2 {
			t.Fatalf("negotiated %d", ch.PreviewVersion())
		}
		retryPreviewCall(t, ctx, ch)
		payload := strings.Repeat("x", chunkSize*2)
		var reply string
		if err := ch.Call(ctx, "echo", payload, &reply); err != nil || payload != reply {
			t.Fatal("legacy chunks failed", err)
		}
	}
	assertSamePair(t, a, b, left, right)
}

func TestModernPreviewRealStallDisconnects(t *testing.T) {
	if os.Getenv("HREADER_SLOW_TEST") != "1" {
		t.Skip("set HREADER_SLOW_TEST=1 for actual socket stall")
	}
	a, b := instance(t, "", echoModern), instance(t, "", echoModern)
	port, stall := testPreviewProxy(t, b.port, false)
	left, _ := dialTestPair(t, a, b, port)
	ctx, stop := context.WithTimeout(t.Context(), 25*time.Second)
	defer stop()
	stall.Store(true)
	var response string
	err := left.Call(ctx, "echo", strings.Repeat("x", modernChunk*4), &response)
	stall.Store(false)
	if err == nil || ctx.Err() != nil {
		t.Fatalf("expected connection-level stall before user timeout, err=%v", err)
	}
	waitNetworkCondition(t, ctx, func() bool { return left.ctx.Err() != nil })
}

func TestModernPreviewCancelRacesCompletion(t *testing.T) {
	type gate struct {
		finish chan struct{}
	}
	started := make(chan gate)
	handler := func(ctx context.Context, secret []byte, method string, body json.RawMessage) (any, error) {
		if method != "race" {
			return echoModern(ctx, secret, method, body)
		}
		g := gate{make(chan struct{})}
		select {
		case started <- g:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		select {
		case <-g.finish:
			return body, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	a, b := instance(t, "", handler), instance(t, "", handler)
	left, right := dialTestPair(t, a, b, b.port)
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	for i := range 16 {
		call, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() {
			var out int
			err := left.Call(call, "race", i, &out)
			if err == nil && out != i {
				err = fmt.Errorf("got %d, want %d", out, i)
			}
			done <- err
		}()
		select {
		case g := <-started:
			go close(g.finish)
			cancel()
		case <-ctx.Done():
			cancel()
			t.Fatal(ctx.Err())
		}
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		retryPreviewCall(t, ctx, left)
	}
	assertSamePair(t, a, b, left, right)
}

func TestQueuedCallCancellationDoesNotCancelOwner(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	handler := func(ctx context.Context, secret []byte, method string, input json.RawMessage) (any, error) {
		if method == "held" {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return echoModern(ctx, secret, method, input)
	}
	a, b := instance(t, "", handler), instance(t, "", handler)
	left, right := dialTestPair(t, a, b, b.port)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { var reply string; done <- left.Call(ctx, "held", "first", &reply) }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	queued, stop := context.WithTimeout(ctx, 30*time.Millisecond)
	defer stop()
	var reply string
	err := left.CallChecked(queued, "echo", "queued", &reply, func() error {
		t.Error("canceled request reached dispatch")
		return nil
	})
	close(release)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	retryPreviewCall(t, ctx, left)
	assertSamePair(t, a, b, left, right)
}
