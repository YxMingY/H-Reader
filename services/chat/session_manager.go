// Package chat - 会话管理
//
// session_manager.go 负责会话的生命周期管理（CRUD 操作）。
package chat

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"hreader/llmkit"
	"hreader/services/book"
	"hreader/services/database"
)

// ============================================================================
// 会话 CRUD 操作
// ============================================================================

// ListSessions 列出指定作用域内的所有会话
//
// 参数：
//   - scopeType: 作用域类型（"library" 或 "book"）
//   - bookPath:  书籍路径（scopeType=="book" 时必需）
//
// 返回：
//   - 按 UpdatedAt 时间倒序排列的会话列表（最新优先）
//   - 错误信息（如果作用域解析失败）
func (c *ChatService) ListSessions(scopeType, bookPath string) ([]ChatSessionSummary, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	scope, err := c.resolveScope(scopeType, bookPath)
	if err != nil {
		return nil, err
	}

	sessions, err := database.Headers[storedChatSession](scope.BookHash, false)
	if err != nil {
		return nil, err
	}
	summaries := make([]ChatSessionSummary, 0, len(sessions))
	for i := range sessions {
		summaries = append(summaries, c.summaryFromStoredSession(&sessions[i]))
	}
	return summaries, nil
}

// CreateSession 创建新的会话
//
// 参数：
//   - scopeType: 作用域类型（"library" 或 "book"）
//   - bookPath:  书籍路径（scopeType=="book" 时必需）
//   - title:     会话标题（为空时默认使用"新会话"）
//
// 会话元数据、消息和上下文在同一事务中保存。
func (c *ChatService) CreateSession(scopeType, bookPath, title string) (ChatSessionSummary, error) {
	return c.createSession(scopeType, bookPath, title, nil)
}

// CreateSessionWithAgent creates a chat with an explicit agent selection.
// The shared configured default is used by CreateSession.
func (c *ChatService) CreateSessionWithAgent(scopeType, bookPath, title string, choice AgentChoice) (ChatSessionSummary, error) {
	return c.createSession(scopeType, bookPath, title, &choice)
}

func (c *ChatService) createSession(scopeType, bookPath, title string, choice *AgentChoice) (ChatSessionSummary, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	scope, err := c.resolveScope(scopeType, bookPath)
	if err != nil {
		return ChatSessionSummary{}, err
	}

	agent := c.defaultAgentChoiceLocked()
	if choice != nil {
		agent, err = c.normalizeAgentChoice(*choice)
		if err != nil {
			return ChatSessionSummary{}, err
		}
	}

	now := time.Now().Format(time.RFC3339)
	sessionID := makeSessionID()
	name := strings.TrimSpace(title)
	if name == "" {
		name = "新会话"
	}

	stored := &storedChatSession{
		SchemaVersion: chatStoreSchemaVersion,
		SessionID:     sessionID,
		ScopeType:     scope.ScopeType,
		BookHash:      scope.BookHash,

		Title:              name,
		CreatedAt:          now,
		UpdatedAt:          now,
		MessageCount:       0,
		LastMessagePreview: "",
		AgentKind:          agent.Kind,
		AgentProfileID:     agent.ProfileID,
		LLMStateJSON:       "",
		Messages:           []ChatMessageRecord{},
	}

	if err := c.persistSession(scope, stored); err != nil {
		return ChatSessionSummary{}, err
	}
	return c.summaryFromStoredSession(stored), nil
}

// LoadSession 加载会话详情（包括完整消息历史和 LLM 状态）
//
// 参数：
//   - scopeType: 作用域类型
//   - bookPath:  书籍路径
//   - sessionID: 会话 ID
//
// 返回：
//   - 完整的会话详情（包含 Summary、Messages、LLMState）
//   - 错误信息（如果会话不存在或读取失败）
func (c *ChatService) LoadSession(scopeType, bookPath, sessionID string) (ChatSessionDetail, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	scope, err := c.resolveScope(scopeType, bookPath)
	if err != nil {
		return ChatSessionDetail{}, err
	}

	stored, err := c.loadStoredSession(scope, sessionID)
	if err != nil {
		return ChatSessionDetail{}, err
	}

	detail := ChatSessionDetail{
		Context:  c.sessionContext(stored),
		Summary:  c.summaryFromStoredSession(stored),
		Messages: stored.Messages,
		LLMState: stored.LLMStateJSON,
	}

	return detail, nil
}

// DeleteSession 删除指定会话
//
// 参数：
//   - scopeType: 作用域类型
//   - bookPath:  书籍路径
//   - sessionID: 要删除的会话 ID
//
// 在事务内删除会话及相关消息、上下文和附件引用。重复删除同一会话不会报错。
func (c *ChatService) DeleteSession(scopeType, bookPath, sessionID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	scope, err := c.resolveScope(scopeType, bookPath)
	if err != nil {
		return err
	}

	c.closeACPConnectionLocked(acpSessionKey(scope, sessionID))
	return c.deleteStoredSession(scope, sessionID)
}

// DeleteEmptySession discards a draft only if no messages have been saved.
func (c *ChatService) DeleteEmptySession(scopeType, bookPath, sessionID string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	scope, err := c.resolveScope(scopeType, bookPath)
	if err != nil {
		return false, err
	}
	stored, err := c.loadStoredSession(scope, sessionID)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if stored != nil && (len(stored.Messages) > 0 || stored.MessageCount > 0) {
		return false, nil
	}
	c.closeACPConnectionLocked(acpSessionKey(scope, sessionID))
	if err := c.deleteStoredSession(scope, sessionID); err != nil {
		return false, err
	}
	return true, nil
}

func (c *ChatService) deleteStoredSession(scope *chatScopeMeta, sessionID string) error {
	return scope.session(sessionID).Delete()
}

// UpdateSessionTitle 更新会话标题
//
// 参数：
//   - scopeType: 作用域类型
//   - bookPath:  书籍路径
//   - sessionID: 会话 ID
//   - title:     新的会话标题
//
// 流程：
//  1. 加载会话数据
//  2. 更新标题字段
//  3. 原子性保存会话和索引
//
// 返回：
//   - 错误信息（如果会话不存在或写入失败）
func (c *ChatService) UpdateSessionTitle(scopeType, bookPath, sessionID, title string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	scope, err := c.resolveScope(scopeType, bookPath)
	if err != nil {
		return err
	}

	stored, err := c.loadStoredSession(scope, sessionID)
	if err != nil {
		return err
	}

	// 更新标题
	stored.TitleManuallySet = true
	stored.Title = strings.TrimSpace(title)
	if stored.Title == "" {
		stored.Title = "新会话"
	}

	// 持久化保存
	if err := c.persistSession(scope, stored); err != nil {
		return err
	}

	return nil
}

// RollbackSessionMessages 回滚会话中最新的 n 条消息对
//
// 参数：
//   - scopeType: 作用域类型（"library" 或 "book"）
//   - bookPath:  书籍路径（scopeType=="book" 时必需）
//   - sessionID: 会话 ID
//   - n:         要删除的消息对数量（1 = 删除最近的 user + assistant 各一条）
//
// 返回：
//   - 实际删除的消息对数量
//   - 错误信息（如果会话不存在或操作失败）
//
// 注意：
//   - 每条消息对包含一条用户消息和一条助手回复
//   - 会同时回滚 History 和 Trace State
//   - 如果 n 大于实际消息对数，会删除所有消息
func (c *ChatService) RollbackSessionMessages(scopeType, bookPath, sessionID string, n int) (int, error) {
	return c.rollbackSessionMessages(scopeType, bookPath, sessionID, n, false)
}

// PrepareSessionMessageEdit removes the last round while retaining its pin positions.
func (c *ChatService) PrepareSessionMessageEdit(scopeType, bookPath, sessionID string) (int, error) {
	return c.rollbackSessionMessages(scopeType, bookPath, sessionID, 1, true)
}

func (c *ChatService) rollbackSessionMessages(scopeType, bookPath, sessionID string, n int, editing bool) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	scope, err := c.resolveScope(scopeType, bookPath)
	if err != nil {
		return 0, err
	}

	stored, err := c.loadStoredSession(scope, sessionID)
	if err != nil {
		return 0, err
	}
	if strings.EqualFold(stored.AgentKind, agentKindACP) {
		return 0, errors.New("外部 Agent 会话不支持编辑或回滚，请继续对话或开始新会话")
	}

	// 恢复 TracedConversation
	conv, err := c.newSessionConversation(stored.LLMStateJSON)
	if err != nil {
		return 0, err
	}

	// 执行回滚
	deletedPairs := conv.RollbackMessages(n)
	if deletedPairs == 0 {
		return 0, nil // 没有可删除的消息
	}

	// 重新导出状态
	newState, err := conv.ExportJSON()
	if err != nil {
		return 0, err
	}

	// 更新存储
	now := time.Now().Format(time.RFC3339)
	stored.LLMStateJSON = newState
	stored.UpdatedAt = now

	// 删除对应的 Messages 记录（每条消息对 = 2 条记录）
	messagesToRemove := deletedPairs * 2
	if messagesToRemove > len(stored.Messages) {
		messagesToRemove = len(stored.Messages)
	}
	firstRemoved := len(stored.Messages) - messagesToRemove
	if scope.ScopeType == chatScopeBook {
		pins, err := book.AnnotationsForSession(scope.BookHash, sessionID, firstRemoved)
		if err != nil {
			return 0, err
		}
		stored.EditedMessagePins = nil
		if editing && len(pins) > 0 {
			stored.EditedMessagePins = &editedMessagePins{MessageIndex: firstRemoved, Pins: pins}
		}
		stored.PendingAnnotationSync = &annotationSync{RemoveFrom: &firstRemoved}
	}
	stored.Messages = stored.Messages[:len(stored.Messages)-messagesToRemove]
	stored.MessageCount = len(stored.Messages)

	// 更新预览
	if len(stored.Messages) > 0 {
		lastMsg := stored.Messages[len(stored.Messages)-1]
		stored.LastMessagePreview = clippedPreview(lastMsg.Content)
	} else {
		stored.LastMessagePreview = ""
	}

	// 持久化保存
	if err := c.persistSession(scope, stored); err != nil {
		return 0, err
	}

	return deletedPairs, nil
}

// ============================================================================
// 辅助方法
// ============================================================================

// newSessionConversation 创建会话专用的 TracedConversation 对象
//
// 参数 llmStateJSON 可以是：
//   - 空字符串：创建全新会话（无历史）
//   - 有效 JSON：从保存的状态恢复会话（包括完整对话历史和思路摘要）
//
// 返回：
//   - 初始化后的 TracedConversation 对象
//   - 错误信息（如果 client 未初始化或 JSON 解析失败）
//
// 注意：
//   - 每个会话都有独立的 conversation 对象，互不影响
//   - 使用与全局会话相同的上下文预算。
func (c *ChatService) newSessionConversation(llmStateJSON string) (*llmkit.TracedConversation, error) {
	if c.sidebar.client == nil {
		return nil, fmt.Errorf("请先在设置中为右侧栏对话选择供应商和模型")
	}

	conv := c.sidebar.client.NewTracedConversation(nil)

	// 如果有保存的状态，恢复到 conversation 中
	if strings.TrimSpace(llmStateJSON) != "" {
		if err := conv.ImportJSON(llmStateJSON); err != nil {
			return nil, fmt.Errorf("restore session failed: %w", err)
		}
	}

	configureConversationBudget(conv)
	return conv, nil
}

// Use a conservative default for user-selected models whose context limits
// are not available to the chat service.
func configureConversationBudget(conv *llmkit.TracedConversation) {
	conv.SetMaxTokens(sidebarOutputReserve)
	conv.SetContextBudget(defaultSidebarBudget, 4)
}
