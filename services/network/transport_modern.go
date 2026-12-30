package network

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

const (
	modernChunk = 32 << 10
	chunkHeader = 13
	requestData = 1
	replyData   = 2
)

var errTransferTooLarge = errors.New("同步预览消息超过 64 MiB")

type chunkWriter struct {
	id    uint64
	round string
	ack   chan uint32
}

func (c *Channel) sendModern(parent context.Context, f frame) error {
	if len(f.Body) > maxBody {
		return errTransferTooLarge
	}
	if err := parent.Err(); err != nil {
		return err
	}
	if len(f.Body) <= modernChunk/2 {
		return c.sendModernEnvelope(f)
	}
	body := f.Body
	f.Body, f.Bytes = nil, len(body)
	direction := requestData
	if f.Kind == "response" {
		direction = replyData
	}
	writer := &chunkWriter{id: f.ID, round: f.Round, ack: make(chan uint32, 1)}
	c.mu.Lock()
	if c.chunkWriters[direction] != nil {
		c.mu.Unlock()
		return errors.New("同步传输方向已占用")
	}
	c.chunkWriters[direction] = writer
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.chunkWriters[direction] = nil
		c.mu.Unlock()
	}()
	if err := c.sendModernEnvelope(f); err != nil {
		return err
	}
	part := make([]byte, chunkHeader+modernChunk)
	part[0] = byte(direction)
	binary.BigEndian.PutUint64(part[1:], f.ID)
	for seq := uint32(0); len(body) > 0; seq++ {
		if err := parent.Err(); err != nil {
			return err
		}
		size := min(modernChunk, len(body))
		binary.BigEndian.PutUint32(part[9:], seq)
		copy(part[chunkHeader:], body[:size])
		if err := c.sendModernPart(websocket.MessageBinary, f.Round, part[:chunkHeader+size]); err != nil {
			return err
		}
		body = body[size:]
		idle, stop := context.WithTimeout(c.ctx, transferIdleTimeout)
		err := awaitChunk(parent, idle, writer, seq)
		stop()
		if errors.Is(err, context.DeadlineExceeded) && parent.Err() == nil {
			_ = c.conn.CloseNow()
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func awaitChunk(parent, idle context.Context, writer *chunkWriter, seq uint32) error {
	for {
		select {
		case <-parent.Done():
			return parent.Err()
		case <-idle.Done():
			return idle.Err()
		case got := <-writer.ack:
			if got == seq {
				return nil
			}
			if got > seq {
				return errors.New("无效的同步分块确认")
			}
		}
	}
}

func (c *Channel) sendModernEnvelope(f frame) error {
	data, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if len(data) > modernChunk {
		return errors.New("同步消息头过长")
	}
	return c.sendModernPart(websocket.MessageText, f.Round, data)
}

func (c *Channel) sendModernPart(kind websocket.MessageType, round string, data []byte) error {
	// Canceling a WebSocket Write mid-message closes the connection. Only a
	// connection-level deadline can interrupt this bounded individual write.
	ctx, stop := context.WithTimeout(c.ctx, transferIdleTimeout)
	defer stop()
	if err := c.conn.Write(ctx, kind, data); err != nil {
		_ = c.conn.CloseNow()
		return errors.New("设备连接已中断，请在重新连接后重试。")
	}
	n := uint64(len(data))
	c.sentBytes.Add(n)
	c.addRoundSent(round, n)
	return nil
}

func (c *Channel) callModern(ctx context.Context, method string, body json.RawMessage, output any) error {
	if len(body) > maxBody {
		return errTransferTooLarge
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	round := c.currentRound()
	c.mu.Lock()
	if c.wait != nil {
		c.mu.Unlock()
		return errors.New("正在等待对方设备响应")
	}
	c.next++
	id := c.next
	wait, canceled := make(chan frame, 1), make(chan struct{}, 1)
	c.wait, c.waitRound, c.cancelAck = wait, round, canceled
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.wait, c.waitRound, c.cancelAck = nil, "", nil
		c.mu.Unlock()
	}()
	err := c.sendModern(ctx, frame{ID: id, Kind: "request", Method: method, Round: round, Body: body})
	if err == nil {
		select {
		case <-ctx.Done():
			err = ctx.Err()
		case <-c.ctx.Done():
			return errors.New("设备连接已中断")
		case reply := <-wait:
			err = ctx.Err()
			if err == nil {
				if reply.Error != "" {
					return errors.New(reply.Error)
				}
				return json.Unmarshal(reply.Body, output)
			}
		}
	}
	if ctx.Err() == nil || c.ctx.Err() != nil {
		return err
	}
	if err := c.sendModernEnvelope(frame{ID: id, Kind: "cancel", Round: round}); err != nil {
		return ctx.Err()
	}
	cleanup, stop := context.WithTimeout(c.ctx, transferIdleTimeout)
	defer stop()
	select {
	case <-canceled:
	case <-cleanup.Done():
		_ = c.conn.CloseNow()
	}
	return ctx.Err()
}

type assemblingFrame struct {
	f        frame
	seq      uint32
	deadline time.Time
}

type modernTask struct {
	f         frame
	cancel    context.CancelFunc
	done      chan struct{}
	canceled  bool
	completed atomic.Bool
}

type peerContextKey struct{}
type channelContextKey struct{}

type AuthenticatedPair struct {
	Local, Peer string
}

func PeerFromContext(ctx context.Context) AuthenticatedPair {
	pair, _ := ctx.Value(peerContextKey{}).(AuthenticatedPair)
	return pair
}

func ChannelFromContext(ctx context.Context) *Channel {
	channel, _ := ctx.Value(channelContextKey{}).(*Channel)
	return channel
}

func (c *Channel) serveModern(handler Handler) error {
	type control struct {
		f     frame
		after func()
	}
	controls := make(chan control, 16)
	linkCtx := context.WithValue(c.ctx, peerContextKey{}, AuthenticatedPair{c.localID, c.peerID})
	ctx, stop := context.WithCancel(context.WithValue(linkCtx, channelContextKey{}, c))
	defer stop()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case item := <-controls:
				if c.sendModernEnvelope(item.f) != nil {
					_ = c.conn.CloseNow()
					return
				}
				if item.after != nil {
					item.after()
				}
			}
		}
	}()
	queue := func(f frame, after func()) {
		select {
		case controls <- control{f, after}:
		case <-ctx.Done():
		default:
			_ = c.conn.CloseNow()
		}
	}

	var pending [3]*assemblingFrame
	var task *modernTask
	var last, canceledThrough uint64
	var lastRound string

	deliver := func(direction int, f frame) {
		if direction == replyData {
			c.mu.Lock()
			if c.wait != nil && f.ID == c.next && f.Round == c.waitRound {
				select {
				case c.wait <- f:
				default:
				}
			}
			c.mu.Unlock()
			return
		}
		reply := frame{ID: f.ID, Kind: "response", Round: f.Round}
		if !c.permits(f.Method) {
			reply.Error = ErrSyncWriteUnavailable.Error()
			queue(reply, nil)
			return
		}
		switch f.Method {
		case "preview.begin", "preview.end":
			reply.Body, _ = json.Marshal(c.reservation(f.Method))
			queue(reply, nil)
			return
		case "preview.roundStats":
			var round string
			if json.Unmarshal(f.Body, &round) != nil || len(round) > 64 {
				reply.Error = "无效的同步诊断请求"
			} else {
				reply.Body, _ = json.Marshal(c.ConsumeRoundTransferStats(round))
			}
			queue(reply, nil)
			return
		}
		var previous <-chan struct{}
		if task != nil {
			select {
			case <-task.done:
			default:
				if !task.completed.Load() {
					reply.Error = "对方正在处理同步预览"
					queue(reply, nil)
					return
				}
				previous = task.done
			}
		}
		callCtx, cancel := context.WithTimeout(ctx, previewHandlerTimeout)
		task = &modernTask{f: f, cancel: cancel, done: make(chan struct{})}
		go func(task *modernTask) {
			defer close(task.done)
			defer task.cancel()
			if previous != nil {
				select {
				case <-previous:
				case <-callCtx.Done():
					return
				}
			}
			value, err := handler(callCtx, c.secret, f.Method, f.Body)
			if err == nil && callCtx.Err() == nil {
				reply.Body, err = json.Marshal(value)
			}
			if err != nil {
				reply.Error = err.Error()
			}
			if callCtx.Err() != nil {
				return
			}
			task.completed.Store(true)
			if err = c.sendModern(callCtx, reply); errors.Is(err, errTransferTooLarge) && callCtx.Err() == nil {
				queue(frame{ID: f.ID, Kind: "response", Round: f.Round, Error: err.Error()}, nil)
			} else if err != nil && callCtx.Err() == nil {
				_ = c.conn.CloseNow()
			}
		}(task)
	}

	for {
		deadline := time.Now().Add(previewHandlerTimeout)
		bounded := false
		for _, part := range pending {
			if part != nil && part.deadline.Before(deadline) {
				deadline = part.deadline
				bounded = true
			}
		}
		readCtx := ctx
		afterRead := func() {}
		if bounded {
			readCtx, afterRead = context.WithDeadline(ctx, deadline)
		}
		kind, data, err := c.conn.Read(readCtx)
		afterRead()
		if err != nil {
			return err
		}
		c.receivedBytes.Add(uint64(len(data)))
		if kind == websocket.MessageBinary {
			if len(data) <= chunkHeader || len(data) > chunkHeader+modernChunk {
				return errors.New("无效的同步分块大小")
			}
			direction := int(data[0])
			if direction != requestData && direction != replyData {
				return errors.New("无效的同步分块方向")
			}
			id, seq := binary.BigEndian.Uint64(data[1:]), binary.BigEndian.Uint32(data[9:])
			part := pending[direction]
			if part == nil || part.f.ID != id {
				c.mu.Lock()
				pastReply := direction == replyData && id <= c.next
				c.mu.Unlock()
				if direction == requestData && id <= canceledThrough || pastReply {
					continue
				}
				return errors.New("未登记的同步分块")
			}
			body := data[chunkHeader:]
			if seq != part.seq || len(body) != min(modernChunk, part.f.Bytes-len(part.f.Body)) {
				return errors.New("同步分块顺序或长度无效")
			}
			part.f.Body = append(part.f.Body, body...)
			part.seq++
			part.deadline = time.Now().Add(transferIdleTimeout)
			c.addRoundReceived(part.f.Round, uint64(len(data)))
			complete := len(part.f.Body) == part.f.Bytes
			ack := frame{ID: id, Kind: "chunkAck", Round: part.f.Round, Stream: direction, Part: seq}
			if !complete {
				queue(ack, nil)
				continue
			}
			if !json.Valid(part.f.Body) {
				return errors.New("无效的同步消息内容")
			}
			pending[direction] = nil
			if direction == replyData {
				queue(ack, func() { deliver(direction, part.f) })
			} else {
				queue(ack, nil)
				deliver(direction, part.f)
			}
			continue
		}
		var f frame
		if kind != websocket.MessageText || len(data) > modernChunk || json.Unmarshal(data, &f) != nil ||
			f.ID == 0 || len(f.Round) > 64 || len(f.Method) > 128 || f.Bytes < 0 || f.Bytes > maxBody {
			return errors.New("无效的同步消息头")
		}
		c.addRoundReceived(f.Round, uint64(len(data)))
		switch f.Kind {
		case "chunkAck":
			if f.Stream != requestData && f.Stream != replyData {
				return errors.New("无效的同步分块确认方向")
			}
			c.mu.Lock()
			writer := c.chunkWriters[f.Stream]
			if writer != nil && writer.id == f.ID && writer.round == f.Round {
				select {
				case writer.ack <- f.Part:
				default:
				}
			}
			c.mu.Unlock()
		case "cancelled":
			c.mu.Lock()
			if c.cancelAck != nil && f.ID == c.next && f.Round == c.waitRound {
				if part := pending[replyData]; part != nil && part.f.ID == f.ID {
					pending[replyData] = nil
				}
				select {
				case c.cancelAck <- struct{}{}:
				default:
				}
			}
			c.mu.Unlock()
		case "cancel":
			if f.ID < last || f.ID <= canceledThrough {
				continue
			}
			if f.ID == last && f.Round != lastRound {
				return errors.New("取消请求与同步任务不匹配")
			}
			// A cancellation may arrive before the request header was sent.
			last, lastRound, canceledThrough = f.ID, f.Round, f.ID
			pending[requestData] = nil
			ack := frame{ID: f.ID, Kind: "cancelled", Round: f.Round}
			if task != nil && task.f.ID == f.ID && !task.canceled {
				task.canceled = true
				task.cancel()
				go func(done <-chan struct{}) {
					select {
					case <-done:
						queue(ack, nil)
					case <-ctx.Done():
					}
				}(task.done)
			} else {
				queue(ack, nil)
			}
		case "request", "response":
			direction := requestData
			if f.Kind == "request" {
				if f.ID <= canceledThrough {
					continue
				}
				if f.ID <= last {
					return errors.New("同步请求编号重复")
				}
				last, lastRound = f.ID, f.Round
			} else {
				c.mu.Lock()
				expected := c.wait != nil && f.ID == c.next && f.Round == c.waitRound
				c.mu.Unlock()
				if !expected {
					continue
				}
				direction = replyData
			}
			if pending[direction] != nil || f.Bytes > 0 && len(f.Body) != 0 {
				return errors.New("同步分块数据重叠")
			}
			if f.Bytes == 0 {
				deliver(direction, f)
			} else {
				pending[direction] = &assemblingFrame{f: f, deadline: time.Now().Add(transferIdleTimeout)}
			}
		default:
			return errors.New("未知同步消息类型")
		}
	}
}
