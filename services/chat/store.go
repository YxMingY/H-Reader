// Package chat manages scoped conversations and persistent reading context.
package chat

import (
	"fmt"
	"strings"
	"time"

	"hreader/services/book"
	"hreader/services/database"
)

// ============================================================================
// 工具函数
// ============================================================================

// normalizeScopeType 规范化作用域类型
//
// 参数：
//   - scopeType: 原始作用域类型字符串
//
// 返回：
//   - 规范化后的类型（"library" 或 "book"）
//   - 空值默认为 "library"
func normalizeScopeType(scopeType string) string {
	v := strings.ToLower(strings.TrimSpace(scopeType))
	if v == "" {
		return chatScopeLibrary
	}
	return v
}

// makeSessionID 生成唯一的会话 ID，基于纳秒级时间戳
//
// 格式：s_<nanoseconds>
// 例如：s_1747468800123456789
//
// 返回：
//   - 唯一的会话 ID 字符串
func makeSessionID() string {
	return fmt.Sprintf("s_%d", time.Now().UnixNano())
}

// clippedPreview 生成消息预览文本，最多 80 字符
//
// 用于在会话列表中显示最后一条消息的简短预览。
//
// 参数：
//   - text: 原始消息文本
//
// 返回：
//   - 裁剪后的预览文本（超过 80 字符会被截断）
func clippedPreview(text string) string {
	trimmed := strings.TrimSpace(text)
	if len(trimmed) <= 80 {
		return trimmed
	}
	return trimmed[:80]
}

// extractTitleFromFirstMessage 从用户的第一条消息中提取会话标题
//
// 提取规则：
//   - 取第一句话（以句号、问号、感叹号或换行符为界）
//   - 最多保留 30 个字符
//   - 如果消息过短，直接使用整个消息
//
// 参数：
//   - message: 用户的消息文本
//
// 返回：
//   - 提取的标题字符串
func extractTitleFromFirstMessage(message string) string {
	trimmed := strings.TrimSpace(message)
	if trimmed == "" {
		return "新会话"
	}

	firstSentence := trimmed
	if end := strings.IndexAny(trimmed, "。？！.?!\n"); end >= 0 {
		firstSentence = strings.TrimSpace(trimmed[:end])
	}
	runes := []rune(firstSentence)
	if len(runes) > 30 {
		firstSentence = string(runes[:30]) + "..."
	}

	// 如果结果为空，使用默认值
	if firstSentence == "" {
		return "新会话"
	}

	return firstSentence
}

// ============================================================================
// 路径解析
// ============================================================================

func (s *chatScopeMeta) session(id string) database.Session {
	return database.Session{Book: s.BookHash, ID: id}
}

// resolveScope 根据作用域类型和书籍信息解析得到作用域元数据
//
// 对于 book 作用域，会计算书籍内容哈希以确定唯一的存储目录。
//
// 参数：
//   - scopeType: 作用域类型（"library" 或 "book"）
//   - bookPath:  书籍路径（scopeType=="book" 时必需）
//
// 返回：
//   - 作用域元数据（包含目录路径等信息）
//   - 错误信息（如果作用域类型不支持或书籍路径无效）
func (c *ChatService) resolveScope(scopeType, bookPath string) (*chatScopeMeta, error) {
	normalizedScope := normalizeScopeType(scopeType)
	if normalizedScope == chatScopeLibrary {
		return &chatScopeMeta{
			ScopeType: chatScopeLibrary,
		}, nil
	}

	if normalizedScope != chatScopeBook {
		return nil, fmt.Errorf("unsupported scope type: %s", scopeType)
	}

	cleanPath := strings.TrimSpace(bookPath)
	if cleanPath == "" {
		return nil, fmt.Errorf("book path is required for book scope")
	}

	// 计算书籍内容哈希
	bookHash, err := book.CalculateFileHash(cleanPath)
	if err != nil {
		return nil, fmt.Errorf("failed to hash book content: %w", err)
	}

	return &chatScopeMeta{
		ScopeType: chatScopeBook,
		BookHash:  bookHash,
		BookPath:  cleanPath,
	}, nil
}

// ============================================================================
// 会话摘要

// summaryFromStoredSession 从存储的会话数据生成会话摘要
//
// 用于更新索引时提取关键信息（不包含完整的 LLMState 和 Messages）。
//
// 参数：
//   - s: 存储的完整会话数据
//
// 返回：
//   - 会话摘要对象
func (c *ChatService) summaryFromStoredSession(s *storedChatSession) ChatSessionSummary {
	return ChatSessionSummary{
		SessionID:          s.SessionID,
		ScopeType:          s.ScopeType,
		BookHash:           s.BookHash,
		BookPath:           s.BookPath,
		Title:              s.Title,
		CreatedAt:          s.CreatedAt,
		UpdatedAt:          s.UpdatedAt,
		MessageCount:       s.MessageCount,
		LastMessagePreview: s.LastMessagePreview,
		Agent:              c.agentInfo(s),
	}
}

func (c *ChatService) loadStoredSession(scope *chatScopeMeta, sessionID string) (*storedChatSession, error) {
	if strings.TrimSpace(sessionID) == "" {
		return nil, fmt.Errorf("session id is required")
	}

	var stored storedChatSession
	if err := scope.session(sessionID).Load(&stored); err != nil {
		return nil, err
	}

	// 确保 Messages 不为 nil
	if stored.Messages == nil {
		stored.Messages = []ChatMessageRecord{}
	}

	// 兼容旧版本格式
	if stored.SchemaVersion == 0 {
		stored.SchemaVersion = chatStoreSchemaVersion
	}

	if stored.PendingAnnotationSync != nil {
		// Finish any interrupted V1 pin operation when the session is first opened.
		if err := saveSession(scope, &stored); err != nil {
			return nil, err
		}
	}
	return &stored, nil
}

// Persist the session, messages and model state in one transaction.
func (c *ChatService) persistSession(scope *chatScopeMeta, stored *storedChatSession) error {
	stored.SchemaVersion = chatStoreSchemaVersion
	if pending := stored.EditedMessagePins; pending != nil && pending.MessageIndex >= 0 && pending.MessageIndex <= len(stored.Messages)-2 {
		pins := make([]book.Annotation, 0, len(pending.Pins))
		for _, pin := range pending.Pins {
			if pin.MessageIndex < pending.MessageIndex || pin.MessageIndex >= pending.MessageIndex+2 {
				continue
			}
			pin.Note = stored.Messages[pin.MessageIndex].Content
			pins = append(pins, pin)
		}
		stored.PendingAnnotationSync = &annotationSync{Upserts: pins}
		stored.EditedMessagePins = nil
	}
	return saveSession(scope, stored)
}

func saveSession(scope *chatScopeMeta, stored *storedChatSession) error {
	session := scope.session(stored.SessionID)
	change := stored.PendingAnnotationSync
	if change == nil {
		return session.Save(stored)
	}
	stored.PendingAnnotationSync = nil
	if err := session.SaveWithPins(stored, change.RemoveFrom, change.Upserts); err != nil {
		stored.PendingAnnotationSync = change
		return err
	}
	return nil
}
