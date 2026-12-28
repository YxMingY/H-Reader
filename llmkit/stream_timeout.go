package llmkit

import (
	"context"
	"fmt"
	"sync"
	"time"
)

type streamActivityKey struct{}

// One sequential send owns this watch. Only the turn deadline runs between
// requests (including local tool execution and context preparation).
type streamWatch struct {
	mu                                       sync.Mutex
	cancel                                   context.CancelCauseFunc
	first, idle                              time.Duration
	timer                                    *time.Timer
	deadline                                 time.Time
	round, beats                             int
	started, lastFrame, lastBeat, lastOutput time.Time
	firstText, lastText                      time.Time
	reasoning, tool, headers                 bool
}

func watchFor(ctx context.Context) *streamWatch {
	w, _ := ctx.Value(streamActivityKey{}).(*streamWatch)
	return w
}

// WithStreamTimeouts bounds the turn as a whole and each streaming attempt separately.
func WithStreamTimeouts(parent context.Context, first, idle, total time.Duration) (context.Context, context.CancelFunc) {
	totalCtx, stop := context.WithTimeoutCause(parent, total, fmt.Errorf("流式请求达到总时长上限（%s）：%w", total, context.DeadlineExceeded))
	ctx, cancel := context.WithCancelCause(totalCtx)
	w := &streamWatch{first: first, idle: idle, cancel: cancel}
	return context.WithValue(ctx, streamActivityKey{}, w), func() {
		w.end()
		cancel(nil)
		stop()
	}
}

func (w *streamWatch) begin() {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.timer != nil {
		w.timer.Stop()
	}
	w.round++
	w.started = time.Now()
	w.lastFrame, w.lastBeat, w.lastOutput = time.Time{}, time.Time{}, time.Time{}
	w.beats = 0
	w.firstText, w.lastText = time.Time{}, time.Time{}
	w.reasoning, w.tool, w.headers = false, false, false
	w.deadline = w.started.Add(w.first)
	round := w.round
	w.timer = time.AfterFunc(w.first, func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		// Stop cannot recall callbacks already waiting for the mutex.
		if w.timer == nil || w.round != round {
			return
		}
		if left := time.Until(w.deadline); left > 0 {
			w.timer.Reset(left)
			return
		}
		if w.lastFrame.IsZero() {
			w.cancel(fmt.Errorf("等待模型首包超时（%s）：%w", w.first, context.DeadlineExceeded))
		} else {
			w.cancel(fmt.Errorf("模型连续 %s 未返回数据：%w", w.idle, context.DeadlineExceeded))
		}
	})
}

func (w *streamWatch) end() {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
}

type streamActivity struct {
	heartbeat, reasoning, content, tool bool
}

func (w *streamWatch) activity(a streamActivity) {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.timer == nil {
		return
	}
	now := time.Now()
	if a.heartbeat {
		w.beats++
		w.lastBeat = now
		// Comments show a live connection but cannot satisfy the first-frame deadline.
		if w.lastFrame.IsZero() {
			return
		}
	} else {
		w.lastFrame = now
		if a.reasoning || a.content || a.tool {
			w.lastOutput = now
		}
		w.reasoning = w.reasoning || a.reasoning
		if a.content {
			if w.firstText.IsZero() {
				w.firstText = now
			}
			w.lastText = now
		}
		w.tool = w.tool || a.tool
	}
	w.deadline = now.Add(w.idle)
	w.timer.Reset(w.idle)
}

// StreamTextTimes returns the latest attempt's start and non-blank text boundaries.
// A new model request resets both text timestamps, including after tool calls.
func StreamTextTimes(ctx context.Context) (start, first, last time.Time) {
	w := watchFor(ctx)
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.started, w.firstText, w.lastText
}

// StreamTimeoutDetails contains only activity metadata from the latest request.
func StreamTimeoutDetails(ctx context.Context) string {
	w := watchFor(ctx)
	if w == nil {
		return ""
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.round == 0 {
		return "尚未发起流式请求"
	}
	now := time.Now()
	age := func(t time.Time) string { return now.Sub(t).Round(time.Millisecond).String() }
	flag := func(b bool) string {
		if b {
			return "有"
		}
		return "无"
	}
	state := "未收到响应头"
	if w.headers {
		state = "已收到响应头"
	}
	if !w.lastFrame.IsZero() {
		state = "已收到数据帧"
	}
	info := fmt.Sprintf("第 %d 次流式请求，%s。推理分片%s，正文%s，工具分片%s，心跳 %d 次。", w.round, state, flag(w.reasoning), flag(!w.firstText.IsZero()), flag(w.tool), w.beats)
	if !w.lastOutput.IsZero() {
		info += "距上次有效输出 " + age(w.lastOutput) + "。"
	} else {
		info += "发起后 " + age(w.started) + " 未收到有效输出。"
	}
	if !w.lastBeat.IsZero() {
		info += "距上次心跳 " + age(w.lastBeat) + "。"
	}
	return info
}
