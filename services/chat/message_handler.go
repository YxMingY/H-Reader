// Package chat - 消息处理
//
// message_handler.go 负责消息的发送和流式传输逻辑。
package chat

import (
	"context"
	"errors"
	"fmt"
	"hreader/llmkit"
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

	release, err := scope.session(sessionID).BeginActivity()
	if err != nil {
		return "", err
	}
	defer release()

	stored, err := c.loadStoredSession(scope, sessionID)
	if err != nil {
		return "", err
	}

	conv, err := c.newSessionConversation(stored.LLMStateJSON)
	if err != nil {
		return "", err
	}

	prompts, err := c.systemPrompts()
	if err != nil {
		return "", err
	}
	conv.SetSystemPrompt(prompts.Sidebar)
	conv.SetContextBudget(effectiveSidebarBudget(c.sidebar, stored.ContextBudget), sidebarProtectedRounds)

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

	// 将用户消息和助手回复添加到消息历史
	now := time.Now().Format(time.RFC3339)
	stored.LLMStateJSON = state
	stored.UpdatedAt = now
	stored.Messages = append(stored.Messages,
		ChatMessageRecord{Role: "user", Content: text, CreatedAt: now},
		ChatMessageRecord{Role: "assistant", Content: reply, ModelUsage: usage, CreatedAt: now},
	)
	stored.MessageCount = len(stored.Messages)
	stored.LastMessagePreview = clippedPreview(reply)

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
	return c.streamSessionQuestion(scopeType, bookPath, sessionID, message, imagePaths, requestID, nil)
}

func (c *ChatService) streamSessionQuestion(scopeType, bookPath, sessionID, message string, imagePaths []string, requestID string, pdf *PDFQuestion) error {
	text := strings.TrimSpace(message)
	if text == "" {
		return fmt.Errorf("message cannot be empty")
	}

	return c.startChatStream(requestID, func(parent context.Context) {
		emit := func(name string, payload any) {
			if parent.Err() == nil {
				_ = application.Get().Event.Emit(name+":"+requestID, payload)
			}
		}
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

		release, err := scope.session(sessionID).BeginActivity()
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

		conv, err := c.newSessionConversation(stored.LLMStateJSON)
		if err != nil {
			emit("chat_stream_error", err.Error())
			return
		}

		prompts, err := c.systemPrompts()
		if err != nil {
			emit("chat_stream_error", err.Error())
			return
		}
		if pdf == nil {
			conv.SetSystemPrompt(prompts.Sidebar)
		}
		conv.SetContextBudget(effectiveSidebarBudget(c.sidebar, stored.ContextBudget), sidebarProtectedRounds)

		for _, imgPath := range imagePaths {
			conv.AddImage(imgPath)
		}

		modelText := text
		if pdf != nil {
			pdf.Message = text
			modelText = pdfSelectionMessage(*pdf)
		}
		conv.AddText(modelText)
		ctx, cancel := llmkit.WithStreamTimeouts(parent, streamFirstTimeout, streamIdleTimeout, streamTotalTimeout)
		defer cancel()

		// 流式回调：每收到一个文本块就发送给前端
		var full string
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
		cb := func(chunk string) error {
			if chunk == "" {
				return nil
			}
			full += chunk
			emitChunk(streamChunk{Text: chunk})
			return nil
		}

		var usage []ModelRequestUsage
		ctx = observeSidebarRequests(ctx, func(estimated int) {
			emit("chat_context", estimated)
		}, &usage)
		var sources []PDFSource
		var anchors []PDFAnchor
		if pdf != nil {
			anchors = pdf.selectionAnchors()
			sources, err = c.sendPDFQuestion(ctx, conv, prompts.Sidebar, *pdf, cb, func(progress llmkit.ToolStreamProgress) {
				if progress.DiscardText {
					full = ""
				}
				if progress.Narration != "" {
					narration = append(narration, progress.Narration)
				}
				emitChunk(streamChunk{Status: pdfToolStatus(progress), Reset: progress.DiscardText, Narration: progress.Narration})
			})
		} else {
			ctx = llmkit.WithStreamRetry(ctx, func() {
				full = ""
				emitChunk(streamChunk{Status: "正在重试", Reset: true})
			})
			err = conv.SendStream(ctx, cb)
		}
		if err == nil {
			err = ctx.Err()
		}
		if err == nil && strings.TrimSpace(full) == "" {
			err = llmkit.ErrEmptyStreamAnswer
		}
		if err != nil {
			if errors.Is(err, llmkit.ErrEmptyStreamAnswer) {
				emit("chat_stream_error", map[string]any{"message": err.Error(), "retryable": true})
			} else {
				emit("chat_stream_error", streamErrorMessage(ctx, err))
			}
			return
		}

		state, err := exportSessionState(conv)
		if err != nil {
			emit("chat_stream_error", err.Error())
			return
		}

		// 保存完整的对话历史和 LLM 状态
		now := time.Now()
		timestamp := now.Format(time.RFC3339Nano)
		stored.LLMStateJSON = state
		stored.UpdatedAt = now.Format(time.RFC3339)
		// 保存用户消息时记录附件（图片）
		stored.Messages = append(stored.Messages,
			ChatMessageRecord{Role: "user", Content: text, Attachments: imagePaths, PDFAnchors: anchors, CreatedAt: timestamp},
			ChatMessageRecord{Role: "assistant", Content: full, PDFSources: sources, ModelUsage: usage, CreatedAt: timestamp, ToolNarration: narration, AnswerStatus: string(answerStatus)},
		)
		stored.MessageCount = len(stored.Messages)
		stored.LastMessagePreview = clippedPreview(full)

		autoTitle := shouldGenerateSessionTitle(stored)
		if autoTitle {
			stored.Title = extractTitleFromFirstMessage(text)
		}

		if err := beginChatStreamSave(ctx); err != nil {
			emit("chat_stream_error", streamErrorMessage(ctx, err))
			return
		}
		if err := c.persistSession(scope, stored); err != nil {
			emit("chat_stream_error", err.Error())
			return
		}

		emit("chat_done", stored.Messages[len(stored.Messages)-1])
		if autoTitle {
			job := sessionTitleJob{
				client: c.sidebar.client, scope: scope, sessionID: sessionID,
				fallback: stored.Title, firstReplyAt: timestamp, question: text, answer: full,
			}
			go c.publishSessionTitle(job)
		}
	})
}

func streamErrorMessage(ctx context.Context, err error) string {
	if cause := context.Cause(ctx); errors.Is(cause, context.DeadlineExceeded) {
		return cause.Error()
	}
	return err.Error()
}
