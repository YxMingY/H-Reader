package network

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

const (
	chunkSize                 = 256 << 10
	maxBody                   = 64 << 20
	transferIdleTimeout       = 15 * time.Second
	previewReservationTimeout = 5 * time.Minute
	previewHandlerTimeout     = 5 * time.Minute
)

type Handler func(context.Context, []byte, string, json.RawMessage) (any, error)

type pairPrompt struct{ ID, Name, Token string }

type frame struct {
	ID     uint64
	Kind   string
	Method string          `json:",omitempty"`
	Round  string          `json:",omitempty"`
	Body   json.RawMessage `json:",omitempty"`
	Bytes  int             `json:",omitempty"`
	Error  string          `json:",omitempty"`
	Stream int             `json:",omitempty"`
	Part   uint32          `json:",omitempty"`
}

type TransferStats struct {
	SentBytes     uint64
	ReceivedBytes uint64
}

// Channel carries requests in both directions over the authenticated link.
// Each direction has one outstanding request. The read loop stays free to
// receive replies and cancellation while an incoming request runs.
type Channel struct {
	syncEnabled, autoEnabled bool
	remoteGrant              syncGrant

	library           bool
	shares            func(string) bool
	chatMode          func(string) string
	ctx               context.Context
	conn              *websocket.Conn
	secret            []byte
	mu                sync.Mutex
	writeMu           sync.Mutex
	next              uint64
	outbound          chan struct{}
	wait              chan frame
	waitRound         string
	cancelAck         chan struct{}
	chunkWriters      [3]*chunkWriter
	previewContext    context.Context
	previewDone       chan struct{}
	preview           chan struct{}
	preferred         bool
	claiming          bool
	reservedUntil     time.Time
	previewVersion    int
	writeVersion      int
	generation        string
	writeAuthorized   func(func() error) error
	localID, peerID   string
	remoteReservation context.Context
	endReservation    context.CancelFunc
	sentBytes         atomic.Uint64
	receivedBytes     atomic.Uint64
	roundSeq          atomic.Uint64
	roundMu           sync.Mutex
	activeRound       string
	roundStats        map[string]TransferStats
}

func newChannel(ctx context.Context, c *websocket.Conn, secret []byte, preferred bool, previewVersion int) *Channel {
	c.SetReadLimit(chunkSize)
	return &Channel{
		ctx: ctx, conn: c, secret: secret, preferred: preferred,
		outbound:       make(chan struct{}, 1),
		previewVersion: previewVersion, preview: make(chan struct{}, 1),
		roundStats: map[string]TransferStats{},
	}
}

var (
	ErrDeviceOffline      = errors.New("设备已离线")
	ErrPreviewUnsupported = errors.New("对方版本暂不支持同步预览")
)

func (m *Manager) PreviewChannel(id string) (*Channel, error) {
	m.Lock()
	defer m.Unlock()
	link := m.online[id]
	if link == nil {
		return nil, ErrDeviceOffline
	}
	if link.rpc == nil {
		return nil, ErrPreviewUnsupported
	}
	return link.rpc, nil
}

func (m *Manager) SyncChannel(id string) (*Channel, error) {
	ch, err := m.PreviewChannel(id)
	if err != nil {
		return nil, err
	}
	if !ch.SyncAllowed() {
		return nil, errors.New("双方均需确认允许同步数据")
	}
	return ch, nil
}

func (c *Channel) SyncAllowed() bool {
	return c != nil && c.syncEnabled && c.ctx.Err() == nil
}

func (c *Channel) permits(method string) bool {
	if strings.HasPrefix(method, "library.") {
		return c.SupportsLibraries()
	}
	return c.SyncAllowed()
}

func (c *Channel) AutoAllowed() bool { return c.SyncAllowed() && c.autoEnabled }

func (c *Channel) BeginPreview() (func(), error) {
	if !c.SyncAllowed() {
		return nil, ErrSyncWriteUnavailable
	}
	select {
	case c.preview <- struct{}{}:
		return func() { <-c.preview }, nil
	default:
		return nil, errors.New("正在预览此设备")
	}
}

// BeginComparison reserves a preview on both ends. When both devices
// request it at once, the same device wins on both sides.
func (c *Channel) BeginComparison(ctx context.Context) (func(), error) {
	finish, err := c.BeginPreviewContext(ctx)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	if time.Now().Before(c.reservedUntil) {
		c.mu.Unlock()
		finish()
		return nil, errors.New("对方正在预览此设备")
	}
	c.claiming = true
	c.mu.Unlock()
	release := func() {
		c.mu.Lock()
		c.claiming = false
		c.mu.Unlock()
		finish()
	}
	var granted bool
	err = c.Call(ctx, "preview.begin", nil, &granted)
	if err == nil && !granted {
		release()
		return nil, errors.New("对方正在预览此设备")
	}
	end := func() {
		defer release()
		deadline := 2 * time.Second
		if c.previewVersion >= 3 {
			deadline = transferIdleTimeout
		}
		cleanup, cancel := context.WithTimeout(c.ctx, deadline)
		defer cancel()
		var released bool
		_ = c.Call(cleanup, "preview.end", nil, &released)
	}
	if err != nil {
		end()
		return nil, err
	}
	return end, nil
}

func (c *Channel) BeginPreviewContext(ctx context.Context) (func(), error) {
	if !c.SyncAllowed() {
		return nil, ErrSyncWriteUnavailable
	}
	if c.previewVersion < 3 {
		return c.BeginPreview()
	}
	for {
		c.mu.Lock()
		previous, done := c.previewContext, c.previewDone
		if previous == nil {
			done := make(chan struct{})
			c.previewContext, c.previewDone = ctx, done
			c.mu.Unlock()
			return func() {
				c.mu.Lock()
				c.previewContext, c.previewDone = nil, nil
				close(done)
				c.mu.Unlock()
			}, nil
		}
		c.mu.Unlock()
		if previous.Err() == nil {
			return nil, errors.New("正在预览此设备")
		}
		select {
		case <-done:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-c.ctx.Done():
			return nil, c.ctx.Err()
		}
	}
}

func (c *Channel) reservation(method string) bool {
	switch method {
	case "preview.begin":
		c.mu.Lock()
		defer c.mu.Unlock()
		if (c.claiming && c.preferred) || time.Now().Before(c.reservedUntil) {
			return false
		}
		c.reservedUntil = time.Now().Add(previewReservationTimeout)
		c.remoteReservation, c.endReservation = context.WithDeadline(c.ctx, c.reservedUntil)
		return true
	case "preview.end":
		c.mu.Lock()
		reserved := c.endReservation != nil
		if reserved {
			c.endReservation()
			c.remoteReservation, c.endReservation = nil, nil
			c.reservedUntil = time.Time{}
		}
		c.mu.Unlock()
		return reserved
	default:
		return false
	}
}

func (c *Channel) KeyDigestSecret() []byte {
	return append([]byte(nil), c.secret...)
}

func (c *Channel) PreviewVersion() int { return c.previewVersion }

var ErrSyncWriteUnavailable = errors.New("当前设备连接不支持同步写入")

func (c *Channel) WriteVersion() int { return c.writeVersion }

func (c *Channel) PairingGeneration() string { return c.generation }

func (c *Channel) RemoteComparisonReserved() bool { return c.RemoteComparisonContext() != nil }

// RemoteComparisonContext ends with the reservation, its deadline or the link.
// Unlike the request context it spans the plan and subsequent material calls.
func (c *Channel) RemoteComparisonContext() context.Context {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.remoteReservation == nil || c.remoteReservation.Err() != nil || !time.Now().Before(c.reservedUntil) {
		return nil
	}
	return c.remoteReservation
}

// WithWriteAuthorization orders a local write against link replacement and
// pairing revocation. The callback must perform only a short local operation.
func (c *Channel) WithWriteAuthorization(apply func() error) error {
	if c.writeVersion == 0 || c.writeAuthorized == nil {
		return ErrSyncWriteUnavailable
	}
	return c.writeAuthorized(apply)
}

// PeerIdentities returns the TLS identity fingerprints of the authenticated pair.
func (c *Channel) PeerIdentities() (local, peer string) { return c.localID, c.peerID }

func (c *Channel) TransferStats() TransferStats {
	return TransferStats{SentBytes: c.sentBytes.Load(), ReceivedBytes: c.receivedBytes.Load()}
}

func (c *Channel) NewTransferRoundID() string {
	side := "b"
	if c.preferred {
		side = "a"
	}
	return fmt.Sprintf("%s-%d", side, c.roundSeq.Add(1))
}

func (c *Channel) BeginTransferRound(id string) func() {
	c.roundMu.Lock()
	for round := range c.roundStats {
		if round != id {
			delete(c.roundStats, round)
		}
	}
	c.activeRound = id
	c.roundStats[id] = TransferStats{}
	c.roundMu.Unlock()
	return func() {
		c.roundMu.Lock()
		if c.activeRound == id {
			c.activeRound = ""
		}
		c.roundMu.Unlock()
	}
}

func (c *Channel) RoundTransferStats(id string) TransferStats {
	c.roundMu.Lock()
	defer c.roundMu.Unlock()
	return c.roundStats[id]
}

func (c *Channel) ConsumeRoundTransferStats(id string) TransferStats {
	c.roundMu.Lock()
	defer c.roundMu.Unlock()
	stats := c.roundStats[id]
	delete(c.roundStats, id)
	return stats
}

func (c *Channel) currentRound() string {
	c.roundMu.Lock()
	defer c.roundMu.Unlock()
	return c.activeRound
}

func (c *Channel) PeerRoundTransferStats(ctx context.Context, id string) (TransferStats, error) {
	var stats TransferStats
	if err := c.Call(ctx, "preview.roundStats", id, &stats); err != nil {
		return TransferStats{}, err
	}
	return stats, nil
}

func (c *Channel) addRoundSent(id string, n uint64) {
	if id == "" {
		return
	}
	c.roundMu.Lock()
	if !c.ensureRound(id) {
		c.roundMu.Unlock()
		return
	}
	stats := c.roundStats[id]
	stats.SentBytes += n
	c.roundStats[id] = stats
	c.roundMu.Unlock()
}

func (c *Channel) addRoundReceived(id string, n uint64) {
	if id == "" {
		return
	}
	c.roundMu.Lock()
	if !c.ensureRound(id) {
		c.roundMu.Unlock()
		return
	}
	stats := c.roundStats[id]
	stats.ReceivedBytes += n
	c.roundStats[id] = stats
	c.roundMu.Unlock()
}

// ensureRound is called with roundMu held. Peer-controlled round labels cannot
// indefinitely retain diagnostic state on an otherwise idle connection.
func (c *Channel) ensureRound(id string) bool {
	if _, ok := c.roundStats[id]; ok {
		return true
	}
	if len(id) > 64 {
		return false
	}
	if len(c.roundStats) >= 16 {
		for old := range c.roundStats {
			if old != c.activeRound {
				delete(c.roundStats, old)
				break
			}
		}
	}
	return true
}

func (c *Channel) write(f frame) error {
	return c.writeContext(c.ctx, f)
}

func (c *Channel) writeContext(parent context.Context, f frame) (err error) {
	if len(f.Body) > maxBody {
		return errors.New("同步预览消息超过 64 MiB")
	}
	var chunks []byte
	if len(f.Body) > chunkSize/2 {
		chunks, f.Bytes, f.Body = f.Body, len(f.Body), nil
	}
	envelope, err := json.Marshal(f)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if err := parent.Err(); err != nil {
		return err
	}
	// An interrupted multi-part frame cannot be followed by a cancel frame.
	// Discard that stream and let normal reconnect establish a clean boundary.
	if len(chunks) > 0 {
		stop := context.AfterFunc(parent, func() { _ = c.conn.CloseNow() })
		defer stop()
	}
	writePart := func(fn func(context.Context) error) error {
		ctx, cancel := context.WithTimeout(c.ctx, transferIdleTimeout)
		defer cancel()
		return fn(ctx)
	}
	defer func() {
		if err != nil {
			log.Printf("network preview write failed request=%d bytes=%d canceled=%t cause=%T",
				f.ID, f.Bytes, c.ctx.Err() != nil, err)
			if parent.Err() != nil && c.ctx.Err() == nil {
				err = parent.Err()
			} else {
				err = errors.New("设备连接已中断，请在重新连接后重试。")
			}
		}
	}()
	if err := writePart(func(ctx context.Context) error { return c.conn.Write(ctx, websocket.MessageText, envelope) }); err != nil {
		return err
	}
	chunkBytes := 0
	for len(chunks) > 0 {
		size := min(chunkSize, len(chunks))
		if err := writePart(func(ctx context.Context) error { return c.conn.Write(ctx, websocket.MessageBinary, chunks[:size]) }); err != nil {
			return err
		}
		chunkBytes += size
		chunks = chunks[size:]
		// Wait for a stream acknowledgement before queuing another large chunk.
		// Otherwise megabytes may accumulate ahead of a heartbeat on a slow link.
		if len(chunks) > 0 {
			if err := writePart(c.conn.Ping); err != nil {
				c.conn.CloseNow()
				return err
			}
		}
	}
	written := uint64(len(envelope) + chunkBytes)
	c.sentBytes.Add(written)
	c.addRoundSent(f.Round, written)
	return nil
}

func (c *Channel) read() (frame, error) {
	var f frame
	kind, envelope, err := c.conn.Read(c.ctx)
	if err != nil {
		return f, err
	}
	if kind != websocket.MessageText {
		return f, errors.New("无效的同步消息类型")
	}
	if err = json.Unmarshal(envelope, &f); err != nil {
		return f, err
	}
	if f.Kind == "response" && f.Round == "" && c.previewVersion == 1 {
		// Older peers do not echo the round ID. Only one call can be pending.
		c.mu.Lock()
		if c.wait != nil && c.next == f.ID {
			f.Round = c.currentRound()
		}
		c.mu.Unlock()
	}
	if f.Bytes == 0 {
		read := uint64(len(envelope))
		c.receivedBytes.Add(read)
		c.addRoundReceived(f.Round, read)
		return f, nil
	}
	if f.Bytes < 0 || f.Bytes > maxBody || len(f.Body) != 0 ||
		(f.Kind != "request" && f.Kind != "response") {
		return f, errors.New("无效的同步消息长度")
	}
	for len(f.Body) < f.Bytes {
		ctx, cancel := context.WithTimeout(c.ctx, transferIdleTimeout)
		kind, data, err := c.conn.Read(ctx)
		cancel()
		if err != nil {
			return f, err
		}
		if kind != websocket.MessageBinary || len(data) != min(chunkSize, f.Bytes-len(f.Body)) {
			return f, errors.New("无效的同步消息分块")
		}
		f.Body = append(f.Body, data...)
	}
	if !json.Valid(f.Body) {
		return f, errors.New("无效的同步消息内容")
	}
	read := uint64(len(envelope) + f.Bytes)
	c.receivedBytes.Add(read)
	c.addRoundReceived(f.Round, read)
	return f, nil
}

func (c *Channel) Call(ctx context.Context, method string, input, output any) error {
	return c.CallChecked(ctx, method, input, output, nil)
}

// CallChecked serializes outbound RPCs on modern links. Incoming requests and
// replies remain independent. Check runs after queueing, before dispatch, and
// must not make network calls. Legacy links cannot issue guarded requests.
func (c *Channel) CallChecked(ctx context.Context, method string, input, output any, check func() error) error {
	if !c.permits(method) {
		return ErrSyncWriteUnavailable
	}
	body, err := json.Marshal(input)
	if err != nil {
		return err
	}
	if c.previewVersion >= 3 {
		select {
		case c.outbound <- struct{}{}:
			defer func() { <-c.outbound }()
		case <-ctx.Done():
			return ctx.Err()
		case <-c.ctx.Done():
			return c.ctx.Err()
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := c.ctx.Err(); err != nil {
			return err
		}
		if check != nil {
			if err := check(); err != nil {
				return err
			}
		}
		return c.callModern(ctx, method, body, output)
	}
	if check != nil {
		return ErrSyncWriteUnavailable
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	if c.wait != nil {
		c.mu.Unlock()
		return errors.New("正在等待对方设备响应")
	}
	c.next++
	id := c.next
	wait := make(chan frame, 1)
	c.wait = wait
	c.mu.Unlock()
	defer func() { c.mu.Lock(); c.wait = nil; c.mu.Unlock() }()
	round := c.currentRound()
	if err = c.writeContext(ctx, frame{ID: id, Kind: "request", Method: method, Round: round, Body: body}); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		_ = c.write(frame{ID: id, Kind: "cancel", Round: round})
		return ctx.Err()
	case <-c.ctx.Done():
		return errors.New("设备连接已中断")
	case res := <-wait:
		if err := ctx.Err(); err != nil {
			return err
		}
		if c.ctx.Err() != nil {
			return errors.New("设备连接已中断")
		}
		if res.Error != "" {
			return errors.New(res.Error)
		}
		return json.Unmarshal(res.Body, output)
	}
}

func (c *Channel) serve(handler Handler) error {
	if c.previewVersion >= 3 {
		return c.serveModern(handler)
	}
	var active uint64
	var stop context.CancelFunc
	var done <-chan struct{}
	var last uint64
	for {
		f, err := c.read()
		if err != nil {
			return err
		}
		if f.ID == 0 {
			return errors.New("同步消息缺少编号")
		}
		switch f.Kind {
		case "response":
			c.mu.Lock()
			if c.wait != nil && c.next == f.ID {
				select {
				case c.wait <- f:
				default:
				}
			}
			c.mu.Unlock()
		case "cancel":
			if active == f.ID {
				stop()
			}
		case "request":
			if f.ID <= last {
				return errors.New("同步请求编号重复")
			}
			last = f.ID
			if !c.permits(f.Method) {
				if err := c.write(frame{ID: f.ID, Kind: "response", Round: f.Round, Error: ErrSyncWriteUnavailable.Error()}); err != nil {
					return err
				}
				continue
			}
			if f.Method == "preview.begin" || f.Method == "preview.end" {
				body, _ := json.Marshal(c.reservation(f.Method))
				if err := c.write(frame{ID: f.ID, Kind: "response", Round: f.Round, Body: body}); err != nil {
					return err
				}
				continue
			}
			if f.Method == "preview.roundStats" {
				var round string
				if err := json.Unmarshal(f.Body, &round); err != nil {
					return errors.New("无效的同步诊断请求")
				}
				body, _ := json.Marshal(c.ConsumeRoundTransferStats(round))
				if err := c.write(frame{ID: f.ID, Kind: "response", Body: body}); err != nil {
					return err
				}
				continue
			}
			if done != nil {
				select {
				case <-done:
				default:
					if err := c.write(frame{ID: f.ID, Kind: "response", Round: f.Round, Error: "对方正在处理同步预览"}); err != nil {
						return err
					}
					continue
				}
			}
			ctx, cancel := context.WithTimeout(c.ctx, previewHandlerTimeout)
			finished := make(chan struct{})
			active, stop, done = f.ID, cancel, finished
			go func() {
				defer cancel()
				reply := frame{ID: f.ID, Kind: "response", Round: f.Round}
				value, err := handler(ctx, c.secret, f.Method, f.Body)
				if err == nil {
					reply.Body, err = json.Marshal(value)
				}
				if err != nil {
					reply.Error = err.Error()
				}
				close(finished)
				if ctx.Err() == nil {
					if err := c.writeContext(ctx, reply); err != nil && ctx.Err() == nil {
						_ = c.write(frame{ID: f.ID, Kind: "response", Round: f.Round, Error: err.Error()})
					}
				}
			}()
		default:
			return errors.New("未知同步消息类型")
		}
	}
}
