package network

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

const (
	chunkSize = 256 << 10
	maxBody   = 64 << 20
)

type Handler func(context.Context, []byte, string, json.RawMessage) (any, error)

type pairPrompt struct{ ID, Name, Token string }

type frame struct {
	ID     uint64
	Kind   string
	Method string          `json:",omitempty"`
	Body   json.RawMessage `json:",omitempty"`
	Bytes  int             `json:",omitempty"`
	Error  string          `json:",omitempty"`
}

// Channel carries requests in both directions over the authenticated link.
// Each direction has one outstanding request. The read loop stays free to
// receive replies and cancellation while an incoming request runs.
type Channel struct {
	ctx           context.Context
	conn          *websocket.Conn
	secret        []byte
	mu            sync.Mutex
	writeMu       sync.Mutex
	next          uint64
	wait          chan frame
	preview       chan struct{}
	preferred     bool
	claiming      bool
	reservedUntil time.Time
}

func newChannel(ctx context.Context, c *websocket.Conn, secret []byte, preferred bool) *Channel {
	c.SetReadLimit(chunkSize)
	return &Channel{ctx: ctx, conn: c, secret: secret, preferred: preferred, preview: make(chan struct{}, 1)}
}

func (m *Manager) PreviewChannel(id string) (*Channel, error) {
	m.Lock()
	defer m.Unlock()
	link := m.online[id]
	if link == nil {
		return nil, errors.New("设备已离线")
	}
	if link.rpc == nil {
		return nil, errors.New("对方版本暂不支持同步预览")
	}
	return link.rpc, nil
}

func (c *Channel) BeginPreview() (func(), error) {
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
	finish, err := c.BeginPreview()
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
		cleanup, cancel := context.WithTimeout(c.ctx, 2*time.Second)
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

func (c *Channel) reservation(method string) bool {
	switch method {
	case "preview.begin":
		c.mu.Lock()
		defer c.mu.Unlock()
		if (c.claiming && c.preferred) || time.Now().Before(c.reservedUntil) {
			return false
		}
		c.reservedUntil = time.Now().Add(time.Minute)
		return true
	case "preview.end":
		c.mu.Lock()
		c.reservedUntil = time.Time{}
		c.mu.Unlock()
		return true
	default:
		return false
	}
}

func (c *Channel) KeyDigestSecret() []byte {
	return append([]byte(nil), c.secret...)
}

func (c *Channel) write(f frame) (err error) {
	if len(f.Body) > maxBody {
		return errors.New("同步预览消息超过 64 MiB")
	}
	var chunks []byte
	if len(f.Body) > chunkSize/2 {
		chunks, f.Bytes, f.Body = f.Body, len(f.Body), nil
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	ctx, cancel := context.WithTimeout(c.ctx, 25*time.Second)
	defer cancel()
	defer func() {
		if err != nil {
			log.Printf("network preview write failed request=%d bytes=%d timeout=%t canceled=%t cause=%T",
				f.ID, f.Bytes, errors.Is(ctx.Err(), context.DeadlineExceeded), c.ctx.Err() != nil, err)
			err = errors.New("设备连接已中断，请在重新连接后重试。")
		}
	}()
	if err := wsjson.Write(ctx, c.conn, f); err != nil {
		return err
	}
	for len(chunks) > 0 {
		size := min(chunkSize, len(chunks))
		if err := c.conn.Write(ctx, websocket.MessageBinary, chunks[:size]); err != nil {
			return err
		}
		chunks = chunks[size:]
	}
	return nil
}

func (c *Channel) read() (frame, error) {
	var f frame
	if err := wsjson.Read(c.ctx, c.conn, &f); err != nil {
		return f, err
	}
	if f.Bytes == 0 {
		return f, nil
	}
	if f.Bytes < 0 || f.Bytes > maxBody || len(f.Body) != 0 ||
		(f.Kind != "request" && f.Kind != "response") {
		return f, errors.New("无效的同步消息长度")
	}
	ctx, cancel := context.WithTimeout(c.ctx, 25*time.Second)
	defer cancel()
	for len(f.Body) < f.Bytes {
		kind, data, err := c.conn.Read(ctx)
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
	return f, nil
}

func (c *Channel) Call(ctx context.Context, method string, input, output any) error {
	body, err := json.Marshal(input)
	if err != nil {
		return err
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
	if err = c.write(frame{ID: id, Kind: "request", Method: method, Body: body}); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		_ = c.write(frame{ID: id, Kind: "cancel"})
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
			if f.Method == "preview.begin" || f.Method == "preview.end" {
				body, _ := json.Marshal(c.reservation(f.Method))
				if err := c.write(frame{ID: f.ID, Kind: "response", Body: body}); err != nil {
					return err
				}
				continue
			}
			if done != nil {
				select {
				case <-done:
				default:
					if err := c.write(frame{ID: f.ID, Kind: "response", Error: "对方正在处理同步预览"}); err != nil {
						return err
					}
					continue
				}
			}
			ctx, cancel := context.WithTimeout(c.ctx, 45*time.Second)
			finished := make(chan struct{})
			active, stop, done = f.ID, cancel, finished
			go func() {
				defer cancel()
				reply := frame{ID: f.ID, Kind: "response"}
				value, err := handler(ctx, c.secret, f.Method, f.Body)
				if err == nil {
					reply.Body, err = json.Marshal(value)
				}
				if err != nil {
					reply.Error = err.Error()
				}
				close(finished)
				if ctx.Err() == nil {
					if err := c.write(reply); err != nil {
						_ = c.write(frame{ID: f.ID, Kind: "response", Error: err.Error()})
					}
				}
			}()
		default:
			return errors.New("未知同步消息类型")
		}
	}
}
