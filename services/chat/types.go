// Package chat - 聊天服务数据类型定义
//
// types.go 包含所有公开和私有的数据结构、常量定义。
// 这些类型被其他模块（store、session_manager、message_handler 等）使用。
package chat

import (
	"time"

	"hreader/services/book"
)

const (
	// 作用域类型：全局库级会话
	chatScopeLibrary = "library"
	// 作用域类型：单个书籍的会话
	chatScopeBook = "book"
	// 存储格式版本，用于前向/后向兼容性
	chatStoreSchemaVersion = 1

	// 单次 API 调用超时时间（120秒）
	chatTimeout = 120 * time.Second

	streamFirstTimeout = 3 * time.Minute
	streamIdleTimeout  = 90 * time.Second
	streamTotalTimeout = 10 * time.Minute

	agentKindBuiltin = "builtin"
	agentKindACP     = "acp"
)

// AgentChoice is the agent selected for a chat. An empty kind means the
// built-in H-Reader agent; old sessions therefore need no migration.
type AgentChoice struct {
	Kind      string `json:"kind"`
	ProfileID string `json:"profileId,omitempty"`
}

// AgentInfo describes the pinned agent of a saved chat session.
type AgentInfo struct {
	Kind          string `json:"kind"`
	ProfileID     string `json:"profileId,omitempty"`
	Name          string `json:"name"`
	Pinned        bool   `json:"pinned"`
	RestoreFailed bool   `json:"restoreFailed,omitempty"`
}

// ============================================================================
// 公开的数据结构（Wails 前端可见）
// ============================================================================

// ChatSessionSummary 会话摘要，用于列表显示（不包含完整消息历史）
//
// 用途：
//   - 快速展示所有会话列表，避免加载完整的消息历史
//   - 在 UI 中显示会话卡片（标题、时间、预览）
type ChatSessionSummary struct {
	SessionID          string    `json:"session_id"`           // 唯一标识，格式: s_<nanoseconds>
	ScopeType          string    `json:"scope_type"`           // "library" 或 "book"
	BookHash           string    `json:"book_hash,omitempty"`  // 书籍内容 SHA1（仅 book 作用域）
	BookPath           string    `json:"book_path,omitempty"`  // 书籍文件路径（仅 book 作用域）
	Title              string    `json:"title"`                // 用户设置的会话名称
	CreatedAt          string    `json:"created_at"`           // RFC3339 时间戳
	UpdatedAt          string    `json:"updated_at"`           // 最后更新时间（用于排序）
	MessageCount       int       `json:"message_count"`        // 消息总数
	LastMessagePreview string    `json:"last_message_preview"` // 最后一条消息的前 80 字符预览
	Agent              AgentInfo `json:"agent"`
}

// ChatMessageRecord 存储在会话中的单条消息记录
//
// 用途：
//   - 向前端返回完整对话历史供 UI 渲染
//   - 独立于 LLM 状态存储（应用层维护的消息列表）
type ChatMessageRecord struct {
	ModelUsage  []ModelRequestUsage `json:"modelUsage,omitempty"`
	PDFAnchor   *PDFAnchor          `json:"pdfAnchor,omitempty"`
	PDFAnchors  []PDFAnchor         `json:"pdfAnchors,omitempty"`
	PDFSources  []PDFSource         `json:"pdfSources,omitempty"`
	Role        string              `json:"role"`                  // "user" 或 "assistant"
	Content     string              `json:"content"`               // 消息内容（文本）
	Attachments []string            `json:"attachments,omitempty"` // 附件列表（图片路径或 base64）
	CreatedAt   string              `json:"created_at"`            // RFC3339 时间戳
}

// ChatSessionDetail 完整会话详情（前端查看会话时返回）
//
// 包含三部分：
//   - Summary:  会话元数据（标题、时间等）
//   - Messages: UI 显示的消息列表
//   - LLMState: TracedConversation.ExportJSON() 序列化后的状态
type ChatSessionDetail struct {
	Context  SessionContext      `json:"context"`
	Summary  ChatSessionSummary  `json:"summary"`        // 会话元数据
	Messages []ChatMessageRecord `json:"messages"`       // UI 显示的消息列表
	LLMState string              `json:"llm_state_json"` // TracedConversation 状态
}

// ============================================================================
// 私有的数据结构（内部使用）
// ============================================================================

// chatScopeMeta 作用域元数据，用于区分书架与单书会话
//
// 私有结构体，不直接暴露给前端。
// 原文件路径仅在进程内使用。
type chatScopeMeta struct {
	ScopeType string // "library" 或 "book"
	BookHash  string // 书籍内容 SHA1 哈希（仅 book 作用域）
	BookPath  string // 原始书籍文件路径（仅 book 作用域）
}

// annotationSync represents a pin edit or an interrupted V1 operation.
type annotationSync struct {
	RemoveFrom *int              `json:"remove_from,omitempty"`
	Upserts    []book.Annotation `json:"upserts,omitempty"`
}

type editedMessagePins struct {
	MessageIndex int               `json:"message_index"`
	Pins         []book.Annotation `json:"pins"`
}

// storedChatSession 组合数据库中分表保存的会话信息
//
// 包含：
//   - LLM 状态（用于恢复对话上下文）
//   - UI 消息列表（用于前端渲染）
type storedChatSession struct {
	PendingAnnotationSync *annotationSync     `json:"pending_annotation_sync,omitempty"`
	EditedMessagePins     *editedMessagePins  `json:"edited_message_pins,omitempty"`
	ContextBudget         int                 `json:"context_budget,omitempty"`
	SchemaVersion         int                 `json:"schema_version"` // 兼容性版本号
	SessionID             string              `json:"session_id"`
	ScopeType             string              `json:"scope_type"`
	BookHash              string              `json:"book_hash,omitempty"`
	BookPath              string              `json:"book_path,omitempty"`
	TitleManuallySet      bool                `json:"title_manually_set,omitempty"`
	Title                 string              `json:"title"`
	CreatedAt             string              `json:"created_at"`
	UpdatedAt             string              `json:"updated_at"`
	MessageCount          int                 `json:"message_count"`
	LastMessagePreview    string              `json:"last_message_preview"`
	AgentKind             string              `json:"agent_kind,omitempty"`
	AgentProfileID        string              `json:"agent_profile_id,omitempty"`
	AgentPinned           bool                `json:"agent_pinned,omitempty"`
	ACPSessionID          string              `json:"acp_session_id,omitempty"`
	ACPRestoreFailed      bool                `json:"acp_restore_failed,omitempty"`
	LLMStateJSON          string              `json:"llm_state_json"` // TracedConversation 状态，恢复时用 ImportJSON() 反序列化
	Messages              []ChatMessageRecord `json:"messages"`       // 消息历史（应用层维护）
}

// streamChunk carries the zero-based position assigned before Wails dispatch.
type streamChunk struct {
	Sequence int    `json:"sequence"`
	Text     string `json:"text"`
	Status   string `json:"status,omitempty"`
	Reset    bool   `json:"reset,omitempty"`
}
