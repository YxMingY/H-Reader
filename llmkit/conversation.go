package llmkit

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	openai "github.com/sashabaranov/go-openai"
)

// --- 请求配置 (RequestOptions) ---

type RequestOptions struct {
	Temperature float32
	MaxTokens   int
	TopP        float32
}

func DefaultOptions() *RequestOptions {
	return &RequestOptions{
		Temperature: 0.7,
		MaxTokens:   1024,
		TopP:        1.0,
	}
}

func (r *RequestOptions) WithTemperature(t float32) *RequestOptions {
	r.Temperature = t
	return r
}

func (r *RequestOptions) WithMaxTokens(m int) *RequestOptions {
	r.MaxTokens = m
	return r
}

func (r *RequestOptions) WithTopP(p float32) *RequestOptions {
	r.TopP = p
	return r
}

// --- 会话管理器 (Conversation) ---

// conversationTurn keeps all model-visible messages for one completed turn.
type conversationTurn struct {
	ReasoningSource string                         `json:"reasoning_source,omitempty"`
	Evidence        string                         `json:"evidence,omitempty"`
	User            openai.ChatCompletionMessage   `json:"user"`
	ToolMessages    []openai.ChatCompletionMessage `json:"tool_messages,omitempty"`
	Assistant       openai.ChatCompletionMessage   `json:"assistant"`
}

type Conversation struct {
	client         *Client
	turns          []conversationTurn
	CurrentMsg     *MessageBuilder
	MaxHistory     int // Maximum completed turns retained, zero means unlimited.
	SystemPrompt   *openai.ChatCompletionMessage
	systemSummary  string
	RequestOptions *RequestOptions
}

type conversationJSONSnapshot struct {
	Turns          []conversationTurn            `json:"turns"`
	CurrentParts   []openai.ChatMessagePart      `json:"current_parts,omitempty"`
	MaxHistory     int                           `json:"max_history"`
	SystemPrompt   *openai.ChatCompletionMessage `json:"system_prompt,omitempty"`
	RequestOptions *RequestOptions               `json:"request_options,omitempty"`
}

func cloneRequestOptions(opts *RequestOptions) *RequestOptions {
	if opts == nil {
		return nil
	}
	clone := *opts
	return &clone
}

func (conv *Conversation) conversationSnapshot() conversationJSONSnapshot {
	parts := []openai.ChatMessagePart{}
	if conv.CurrentMsg != nil {
		parts = append(parts, conv.CurrentMsg.parts...)
	}

	return conversationJSONSnapshot{
		Turns:          append(make([]conversationTurn, 0, len(conv.turns)), conv.turns...),
		CurrentParts:   parts,
		MaxHistory:     conv.MaxHistory,
		SystemPrompt:   conv.SystemPrompt,
		RequestOptions: cloneRequestOptions(conv.RequestOptions),
	}
}

func (conv *Conversation) applyConversationSnapshot(snapshot conversationJSONSnapshot) error {
	if snapshot.Turns == nil {
		return errors.New("unsupported conversation state: missing turns")
	}
	conv.turns = snapshot.Turns
	conv.MaxHistory = snapshot.MaxHistory
	conv.systemSummary = ""

	if snapshot.SystemPrompt != nil {
		prompt := *snapshot.SystemPrompt
		conv.SystemPrompt = &prompt
	} else {
		conv.SystemPrompt = nil
	}

	if snapshot.RequestOptions != nil {
		conv.RequestOptions = cloneRequestOptions(snapshot.RequestOptions)
	} else {
		conv.RequestOptions = nil
	}

	conv.CurrentMsg = &MessageBuilder{parts: append([]openai.ChatMessagePart(nil), snapshot.CurrentParts...)}
	return nil
}

// ExportJSON 将当前会话状态导出为 JSON 字符串，便于重启后恢复上下文。
func (conv *Conversation) ExportJSON() (string, error) {
	payload, err := json.Marshal(conv.conversationSnapshot())
	if err != nil {
		return "", err
	}
	return string(payload), nil
}

// ImportJSON 从 JSON 字符串恢复会话状态。
func (conv *Conversation) ImportJSON(data string) error {
	data, _, err := MigrateConversationJSON(data)
	if err != nil {
		return err
	}
	var snapshot conversationJSONSnapshot
	if err := json.Unmarshal([]byte(data), &snapshot); err != nil {
		return err
	}
	return conv.applyConversationSnapshot(snapshot)
}

// --- 便捷的链式添加方法 (直接操作内部缓冲区) ---

// AddText 向当前消息缓冲区添加文本
func (conv *Conversation) AddText(text string) *Conversation {
	conv.CurrentMsg.AddText(text)
	return conv
}

// AddImageURL 向当前消息缓冲区添加图片 URL
func (conv *Conversation) AddImageURL(url string) *Conversation {
	conv.CurrentMsg.AddImageURL(url)
	return conv
}

// AddImage 自动识别输入是图片 URL 还是本地文件路径。
// URL 直接发送；本地文件会读取后转为 Base64 再发送。
func (conv *Conversation) AddImage(source string) *Conversation {
	if strings.HasPrefix(source, "http://") || strings.HasPrefix(source, "https://") {
		return conv.AddImageURL(source)
	}

	if strings.HasPrefix(source, "data:") {
		return conv.AddImageBase64(source)
	}

	data, err := os.ReadFile(filepath.Clean(source))
	if err == nil {
		conv.AddImageBase64(base64.StdEncoding.EncodeToString(data))
		return conv
	}

	return conv.AddImageBase64(source)
}

// AddImageBase64 向当前消息缓冲区添加 Base64 图片。
// 默认会按 image/png 处理；如需其他类型，可额外传入 MIME 类型。
func (conv *Conversation) AddImageBase64(data string, mimeType ...string) *Conversation {
	conv.CurrentMsg.AddImageBase64(data, mimeType...)
	return conv
}

// SetMaxHistory limits storage to the most recent n completed turns.
func (conv *Conversation) SetMaxHistory(n int) *Conversation {
	conv.MaxHistory = n
	conv.trimHistory()
	return conv
}

// SetRequestOptions 设置整个请求参数对象；传 nil 时恢复默认值。
func (conv *Conversation) SetRequestOptions(opts *RequestOptions) *Conversation {
	if opts == nil {
		conv.RequestOptions = DefaultOptions()
		return conv
	}
	clone := *opts
	conv.RequestOptions = &clone
	return conv
}

// SetTemperature 设置会话级温度参数。
func (conv *Conversation) SetTemperature(t float32) *Conversation {
	conv.ensureRequestOptions()
	conv.RequestOptions.Temperature = t
	return conv
}

// SetMaxTokens 设置会话级最大输出 token。
func (conv *Conversation) SetMaxTokens(m int) *Conversation {
	conv.ensureRequestOptions()
	conv.RequestOptions.MaxTokens = m
	return conv
}

// SetTopP 设置会话级 top-p 采样参数。
func (conv *Conversation) SetTopP(p float32) *Conversation {
	conv.ensureRequestOptions()
	conv.RequestOptions.TopP = p
	return conv
}

// SetSystemPrompt replaces fixed application instructions while preserving the generated summary.
// Both are sent in the first system message and excluded from history trimming.
func (conv *Conversation) SetSystemPrompt(text string) {
	if text == "" {
		conv.SystemPrompt = nil
		return
	}
	conv.SystemPrompt = &openai.ChatCompletionMessage{
		Role:    openai.ChatMessageRoleSystem,
		Content: text,
	}
}

// setSystemSummary updates generated context without replacing application instructions.
func (conv *Conversation) setSystemSummary(summary string) {
	conv.systemSummary = summary
}

func (conv *Conversation) systemMessage() *openai.ChatCompletionMessage {
	text := conv.systemSummary
	if conv.SystemPrompt != nil {
		text = conv.SystemPrompt.Content
		if conv.systemSummary != "" {
			text += "\n\n" + conv.systemSummary
		}
	}
	if text == "" {
		return nil
	}
	return &openai.ChatCompletionMessage{Role: openai.ChatMessageRoleSystem, Content: text}
}

// ClearCurrentInput 手动清空当前输入缓冲区（通常不需要手动调用，Send 会自动处理）
func (conv *Conversation) ClearCurrentInput() {
	conv.CurrentMsg = NewMessageBuilder()
}

// trimHistory 内部裁剪逻辑
func (conv *Conversation) trimHistory() {
	if conv.MaxHistory > 0 && len(conv.turns) > conv.MaxHistory {
		conv.turns = conv.turns[len(conv.turns)-conv.MaxHistory:]
	}
}

func (conv *Conversation) commitTurn(turn conversationTurn) {
	turn.ReasoningSource = conv.client.reasoningSource
	if turn.ReasoningSource == "" {
		turn.Assistant.ReasoningContent = ""
		for i := range turn.ToolMessages {
			turn.ToolMessages[i].ReasoningContent = ""
		}
	}
	conv.turns = append(conv.turns, turn)
	conv.trimHistory()
	conv.CurrentMsg = NewMessageBuilder()
}

func (conv *Conversation) ensureRequestOptions() {
	if conv.RequestOptions == nil {
		conv.RequestOptions = DefaultOptions()
	}
}

func (conv *Conversation) currentRequestOptions() *RequestOptions {
	conv.ensureRequestOptions()
	clone := *conv.RequestOptions
	return &clone
}

// historyWithSystem 返回用于发送给 LLM 的消息切片：若存在 SystemPrompt，则始终放在最前。
func (conv *Conversation) historyWithSystem() []openai.ChatCompletionMessage {
	msgs := make([]openai.ChatCompletionMessage, 0, 1+2*len(conv.turns))
	if system := conv.systemMessage(); system != nil {
		msgs = append(msgs, *system)
	}
	return append(msgs, conv.expandHistory(0, len(conv.turns))...)
}

// --- 发送方法 (自动读取缓冲区并清空) ---

// Send sends the current input and commits the full turn on success.
func (conv *Conversation) Send(ctx context.Context) (string, error) {
	// Some DashScope models require streaming when thinking is enabled.
	if conv.client.streamReasoning(ctx) {
		var answer strings.Builder
		err := conv.SendStream(ctx, func(chunk string) error {
			answer.WriteString(chunk)
			return nil
		})
		return answer.String(), err
	}
	if len(conv.CurrentMsg.parts) == 0 {
		return "", fmt.Errorf("current message is empty, please AddText or AddImage first")
	}

	userMsg := conv.CurrentMsg.Build()

	options := conv.currentRequestOptions()

	req := openai.ChatCompletionRequest{
		Model:       conv.client.model,
		Messages:    append(conv.historyWithSystem(), userMsg),
		Temperature: options.Temperature,
		MaxTokens:   options.MaxTokens,
		TopP:        options.TopP,
	}

	observer := requestObserver(ctx)
	if observer.OnInput != nil {
		observer.OnInput(estimateRequestInput(req))
	}
	resp, err := conv.client.client.CreateChatCompletion(ctx, conv.client.prepareRequest(ctx, req))
	if err != nil {
		return "", fmt.Errorf("chat error: %w", err)
	}

	if observer.OnUsage != nil {
		observer.OnUsage(&resp.Usage)
	}
	if len(resp.Choices) == 0 {
		return "", fmt.Errorf("no response")
	}

	assistantMsg := resp.Choices[0].Message
	assistantMsg.Role = openai.ChatMessageRoleAssistant
	conv.commitTurn(conversationTurn{User: userMsg, Assistant: assistantMsg})

	return assistantMsg.Content, nil
}

// StreamCallback 流式输出回调函数类型
type StreamCallback func(chunk string) error

// SendStream sends the current input and commits the full turn on success.
func (conv *Conversation) SendStream(ctx context.Context, callback StreamCallback) error {
	if len(conv.CurrentMsg.parts) == 0 {
		return fmt.Errorf("current message is empty")
	}

	userMsg := conv.CurrentMsg.Build()
	options := conv.currentRequestOptions()

	req := openai.ChatCompletionRequest{
		Model:       conv.client.model,
		Messages:    append(conv.historyWithSystem(), userMsg),
		Temperature: options.Temperature,
		MaxTokens:   options.MaxTokens,
		TopP:        options.TopP,
		Stream:      true,
	}

	reset, _ := ctx.Value(streamRetryKey{}).(func())
	for attempt := 0; ; attempt++ {
		emitted := false
		reply, err := conv.receiveToolRound(ctx, req, func(chunk string) error {
			emitted = true
			return callback(chunk)
		}, nil)
		if err != nil {
			return err
		}
		if err := reply.finishError(); err != nil {
			return err
		}
		malformed := malformedToolOutput(reply.Content) || len(reply.ToolCalls) > 0
		empty := strings.TrimSpace(reply.Content) == ""
		if !malformed && !empty {
			conv.commitTurn(conversationTurn{User: userMsg, Assistant: reply.ChatCompletionMessage})
			reply.reportStatus(ctx)
			return nil
		}
		if attempt > 0 || (emitted && reset == nil) {
			if !malformed && empty {
				return ErrEmptyStreamAnswer
			}
			return errMalformedToolOutput
		}
		if reset != nil {
			reset()
		}
		req.Messages = append(req.Messages, openai.ChatCompletionMessage{
			Role: openai.ChatMessageRoleUser, Content: finalAnswerInstruction,
		})
	}
}

// Chat 是 Send 的别名，便于使用更语义化的方法名（兼容外部示例中使用 Chat 的习惯）
func (conv *Conversation) Chat(ctx context.Context) (string, error) {
	return conv.Send(ctx)
}

// RollbackMessages removes up to n complete turns.
func (conv *Conversation) RollbackMessages(n int) int {
	removed := min(max(n, 0), len(conv.turns))
	start := len(conv.turns) - removed
	clear(conv.turns[start:])
	conv.turns = conv.turns[:start]
	return removed
}

// sendWithHistory sends a suffix and commits the new turn to the full history on success.
func (conv *Conversation) sendWithHistory(request Conversation, start int, send func(*Conversation) error) error {
	request.MaxHistory = 0
	request.turns = append([]conversationTurn(nil), conv.turns[start:]...)
	if err := send(&request); err != nil {
		return err
	}
	request.turns = append(conv.turns, request.turns[len(request.turns)-1])
	*conv = request
	return nil
}
