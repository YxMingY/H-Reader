// Package chat - 消息处理
//
// message_handler.go 负责消息的发送和流式传输逻辑。
package chat

import (
	"context"
	"errors"
	"fmt"
	"hreader/llmkit"
	"hreader/services/book"

	"strings"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// ============================================================================
// 同步消息发送
// ============================================================================

// SendMessageInSession 在指定会话中同步发送消息（阻塞直到 LLM 回复）
//
// 参数：
//   - scopeType:  "library" 或 "book"
//   - bookPath:   书籍路径（scopeType=="book" 时必需）
//   - sessionID:  会话 ID
//   - message:    文本消息内容
//   - imagePaths: 附加的图片路径列表（可为 nil）
//
// 流程：
//  1. 从文件加载会话状态（包括 LLMStateJSON 和 Messages）
//  2. 恢复 BudgetConversation 对象（从 LLMStateJSON 反序列化）
//  3. 添加图片和文本到消息缓冲
//  4. 调用 LLM API（阻塞最多 120 秒）
//  5. 序列化新状态到文件（原子操作：临时文件 + rename）
//  6. 更新索引（将该会话移到列表顶部）
//
// 返回：
//   - LLM 的完整回复文本
//   - 错误信息（如果 API 调用失败或文件写入失败）
func (c *ChatService) SendMessageInSession(scopeType, bookPath, sessionID, message string, imagePaths []string) (string, error) {
	text := strings.TrimSpace(message)
	if text == "" {
		return "", fmt.Errorf("message cannot be empty")
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	scope, err := c.resolveScope(scopeType, bookPath)
	if err != nil {
		return "", err
	}

	release, err := scope.beginActivity(sessionID)
	if err != nil {
		return "", err
	}
	defer release()

	stored, err := c.loadStoredSession(scope, sessionID)
	if err != nil {
		return "", err
	}

	q := PDFQuestion{Message: text, Images: imagePaths}
	history, err := stored.requestState(&q)
	if err != nil {
		return "", err
	}
	if scope.ScopeType == chatScopeLibrary {
		history = filterShelfHistory(history, nil)
	}
	conv, err := c.newSessionConversation(history)
	if err != nil {
		return "", err
	}

	prompts, err := c.systemPrompts()
	if err != nil {
		return "", err
	}
	conv.SetSystemPrompt(prompts.Sidebar)
	configureConversationBudget(conv, c.sidebar, stored)

	for _, imgPath := range imagePaths {
		conv.AddImage(imgPath)
	}

	conv.AddText(text)
	ctx, cancel := context.WithTimeout(context.Background(), chatTimeout)
	defer cancel()

	var usage []ModelRequestUsage
	reply, err := conv.Chat(observeSidebarRequests(ctx, nil, &usage))
	if err != nil {
		return "", err
	}

	if strings.TrimSpace(reply) == "" {
		return "", llmkit.ErrEmptyStreamAnswer
	}
	state, err := exportSessionState(conv)
	if err != nil {
		return "", err
	}

	if err := stored.completeTurn(scope, q, ChatMessageRecord{Content: reply, ModelUsage: usage}, state, time.Now()); err != nil {
		return "", err
	}
	if err := c.persistSession(scope, stored); err != nil {
		return "", err
	}

	return reply, nil
}

// ============================================================================
// 异步流式消息发送
// ============================================================================

// StreamSessionQuestion sends sequenced chunks and terminal events on request-specific channels.
func (c *ChatService) StreamSessionQuestion(scopeType, bookPath, sessionID, message string, imagePaths []string, requestID string) error {
	return c.StreamTreeQuestion(scopeType, bookPath, PDFQuestion{SessionID: sessionID, Message: message, Images: imagePaths, RequestID: requestID})
}

// StreamTreeQuestion accepts branch metadata without enabling any PDF tools.
func (c *ChatService) StreamTreeQuestion(scopeType, bookPath string, request PDFQuestion) error {
	request.Anchor, request.Anchors = nil, nil
	return c.streamSessionQuestion(scopeType, bookPath, request, false)
}

func (c *ChatService) streamSessionQuestion(scopeType, bookPath string, q PDFQuestion, pdf bool) error {
	requestID := q.RequestID
	text := strings.TrimSpace(q.Message)
	q.Message = text
	if text == "" {
		return fmt.Errorf("message cannot be empty")
	}

	return c.startChatStream(requestID, func(parent context.Context) {
		emit := func(name string, payload any) {
			if parent.Err() == nil {
				_ = application.Get().Event.Emit(name+":"+requestID, payload)
			}
		}
		c.runSessionQuestion(parent, scopeType, bookPath, q, pdf, emit)
	})
}

// Only sent to the active panel. Timings are not part of session history.
type streamAnswer struct {
	ChatMessageRecord
	Timing streamTiming `json:"timing"`
}

func elapsedMS(start, end time.Time) *int64 {
	if start.IsZero() || end.IsZero() || end.Before(start) {
		return nil
	}
	ms := end.Sub(start).Milliseconds()
	return &ms
}

type streamTiming struct {
	TextSpanMS  *int64 `json:"textSpanMs,omitempty"`
	FirstTextMS *int64 `json:"firstTextMs"`
	TotalMS     int64  `json:"totalMs"`
}

func (c *ChatService) runSessionQuestion(parent context.Context, scopeType, bookPath string, q PDFQuestion, pdf bool, emit func(string, any)) {
	started := time.Now()
	sessionID, text := q.SessionID, q.Message
	c.mu.Lock()
	defer c.mu.Unlock()
	if parent.Err() != nil {
		return
	}

	scope, err := c.resolveScope(scopeType, bookPath)
	if err != nil {
		emit("chat_stream_error", err.Error())
		return
	}

	release, err := scope.beginActivity(sessionID)
	if err != nil {
		emit("chat_stream_error", err.Error())
		return
	}
	defer release()

	stored, err := c.loadStoredSession(scope, sessionID)
	if err != nil {
		emit("chat_stream_error", err.Error())
		return
	}

	history, err := stored.requestState(&q)
	if err != nil {
		emit("chat_stream_error", err.Error())
		return
	}
	if scope.ScopeType == chatScopeLibrary {
		if scope.Peer != "" && q.ReplaceID != "" {
			emit("chat_stream_error", "请从原回答创建分支")
			return
		}
		if q.shelf != nil {
			var catalog *book.Catalog
			var e error
			if q.shelf.library == "" {
				catalog, e = c.globalCatalog(parent, q.shelf)
			} else {
				catalog, e = c.catalog(parent, q.shelf.library, q.shelf.folder)
			}
			if e != nil {
				emit("chat_stream_error", "无法读取当前书库，请刷新后重试")
				return
			}
			q.shelf.catalog = catalog
		}
		history = filterShelfHistory(history, q.shelf)
	}
	conv, err := c.newSessionConversation(history)
	if err != nil {
		emit("chat_stream_error", err.Error())
		return
	}

	prompts, err := c.systemPrompts()
	if err != nil {
		emit("chat_stream_error", err.Error())
		return
	}
	if !pdf {
		conv.SetSystemPrompt(prompts.Sidebar)
	}
	configureConversationBudget(conv, c.sidebar, stored)

	for _, imgPath := range q.Images {
		conv.AddImage(imgPath)
	}

	conv.AddText(sidebarText(q, pdf))
	ctx, cancel := llmkit.WithStreamTimeouts(parent, streamFirstTimeout, streamIdleTimeout, streamTotalTimeout)
	defer cancel()

	// 流式回调：每收到一个文本块就发送给前端
	var full strings.Builder
	var narration []string
	var answerStatus llmkit.StreamAnswerStatus
	ctx = llmkit.WithStreamAnswerStatus(ctx, func(status llmkit.StreamAnswerStatus) {
		answerStatus = status
	})
	var sequence int
	emitChunk := func(chunk streamChunk) {
		chunk.Sequence = sequence
		sequence++
		emit("chat_chunk", chunk)
	}
	var thinking visibleThinking
	cb := func(chunk string) error {
		if chunk == "" {
			return nil
		}
		thinking.pause()
		full.WriteString(chunk)
		emitChunk(streamChunk{Text: chunk})
		return nil
	}

	ctx = llmkit.WithVisibleReasoning(ctx, thinking.sender(emitChunk))
	var usage []ModelRequestUsage
	ctx = observeSidebarRequests(ctx, func(estimated int) {
		emit("chat_context", estimated)
	}, &usage)
	var sources []PDFSource
	if pdf || q.shelf != nil {
		send := c.sendPDFQuestion
		if q.shelf != nil {
			send = c.sendShelfQuestion
		}
		sources, err = send(ctx, conv, prompts.Sidebar, q, cb, func(progress llmkit.ToolStreamProgress) {
			thinking.pause()
			if progress.DiscardText {
				full.Reset()
			}
			if progress.Narration != "" {
				narration = append(narration, progress.Narration)
			}
			emitChunk(streamChunk{Status: pdfToolStatus(progress), Reset: progress.DiscardText, Narration: progress.Narration})
		})
	} else {
		ctx = llmkit.WithStreamRetry(ctx, func() {
			full.Reset()
			emitChunk(streamChunk{Status: "正在重试", Reset: true})
		})
		err = conv.SendStream(ctx, cb)
	}
	if err == nil {
		err = ctx.Err()
	}
	if err == nil && strings.TrimSpace(full.String()) == "" {
		err = llmkit.ErrEmptyStreamAnswer
	}
	if err != nil {
		if errors.Is(err, llmkit.ErrEmptyStreamAnswer) || errors.Is(err, llmkit.ErrReasoningLimit) || errors.Is(err, llmkit.ErrOutputLimit) {
			emit("chat_stream_error", map[string]any{"message": err.Error(), "retryable": true})
		} else {
			message := streamErrorMessage(ctx, err)
			if q.shelf != nil {
				lower := strings.ToLower(message)
				if strings.Contains(lower, "tool") && (strings.Contains(lower, "support") || strings.Contains(lower, "unknown parameter")) {
					message = "当前模型无法查阅书库。请关闭查阅后继续普通聊天，或切换支持工具调用的模型。"
				}
			}
			emit("chat_stream_error", message)
		}
		return
	}

	state, err := exportSessionState(conv)
	if err != nil {
		emit("chat_stream_error", err.Error())
		return
	}

	answer := ChatMessageRecord{Reasoning: thinking.text.String(), ReasoningMS: thinking.ms, Content: full.String(), PDFSources: sources, ModelUsage: usage, ToolNarration: narration, AnswerStatus: string(answerStatus)}
	if err := stored.completeTurn(scope, q, answer, state, time.Now()); err != nil {
		emit("chat_stream_error", err.Error())
		return
	}
	answer = stored.Messages[len(stored.Messages)-1]
	answer.ModelTurn = nil
	autoTitle := scope.Peer == "" && shouldGenerateSessionTitle(stored)
	if autoTitle {
		stored.Title = extractTitleFromFirstMessage(text)
	}

	if err := beginChatStreamSave(ctx); err != nil {
		emit("chat_stream_error", streamErrorMessage(ctx, err))
		return
	}
	if scope.Peer != "" {
		err = c.remoteCall(scope, "append", sessionID, "", stored.Messages[len(stored.Messages)-2:], new(bool))
	} else {
		err = c.persistSession(scope, stored)
	}
	if err != nil {
		emit("chat_stream_error", err.Error())
		return
	}

	requestStart, first, last := llmkit.StreamTextTimes(ctx)
	timing := streamTiming{
		TotalMS:     time.Since(started).Milliseconds(),
		FirstTextMS: elapsedMS(requestStart, first),
		TextSpanMS:  elapsedMS(first, last),
	}
	emit("chat_done", streamAnswer{ChatMessageRecord: answer, Timing: timing})
	if autoTitle {
		job := sessionTitleJob{
			client: c.sidebar.client, scope: scope, sessionID: sessionID,
			fallback: stored.Title, firstReplyAt: answer.CreatedAt, question: text, answer: full.String(),
		}
		go c.publishSessionTitle(job)
	}
}

func streamErrorMessage(ctx context.Context, err error) string {
	if cause := context.Cause(ctx); errors.Is(cause, context.DeadlineExceeded) {
		return cause.Error() + "。" + llmkit.StreamTimeoutDetails(ctx)
	}
	return err.Error()
}

// Keep provider-visible text separate from answer Markdown and client history prompts.
type visibleThinking struct {
	text  strings.Builder
	since time.Time
	ms    int64
}

func (v *visibleThinking) pause() {
	if !v.since.IsZero() {
		v.ms += time.Since(v.since).Milliseconds()
		v.since = time.Time{}
	}
}

func (v *visibleThinking) sender(emit func(streamChunk)) func(string) {
	return func(part string) {
		if v.since.IsZero() {
			if v.text.Len() > 0 {
				part = "\n\n" + part
			}
			v.since = time.Now()
		}
		v.text.WriteString(part)
		emit(streamChunk{Reasoning: part, Status: "模型正在推理"})
	}
}
