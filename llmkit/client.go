package llmkit

import (
	"context"
	"fmt"
	"slices"
	"strings"

	openai "github.com/sashabaranov/go-openai"
)

// ProviderType 定义支持的厂商
type ProviderType string

const (
	ProviderOpenAI   ProviderType = "openai"
	ProviderZhipu    ProviderType = "zhipu"
	ProviderAliyun   ProviderType = "aliyun"
	ProviderMoonshot ProviderType = "moonshot"
	ProviderDeepSeek ProviderType = "deepseek"
)

// Config 客户端配置
type Config struct {
	Provider       ProviderType
	APIKey         string
	Model          string
	BaseURL        string // 可选，为空则自动根据 Provider 设置
	ReasoningLevel string
}

// Client 封装后的客户端
type Client struct {
	client                *openai.Client
	model                 string
	reasoningMode         reasoningMode
	reasoningValue        string
	reasoningLevel        string
	openAIReasoningParams bool
	reasoningSource       string
}

// NewClient 创建一个新的 LLM 客户端
func NewClient(cfg Config) (*Client, error) {
	return newClient(cfg, openai.DefaultConfig(cfg.APIKey))
}

func newClient(cfg Config, config openai.ClientConfig) (*Client, error) {
	if cfg.APIKey == "" {
		return nil, fmt.Errorf("API Key cannot be empty")
	}

	// 自动设置 BaseURL
	if cfg.BaseURL == "" {
		switch strings.ToLower(string(cfg.Provider)) {
		case string(ProviderOpenAI):
			config.BaseURL = "https://api.openai.com/v1/"
		case string(ProviderZhipu), "glm":
			config.BaseURL = "https://open.bigmodel.cn/api/paas/v4/"
		case string(ProviderAliyun):
			config.BaseURL = "https://dashscope.aliyuncs.com/compatible-mode/v1/"
		case string(ProviderMoonshot):
			config.BaseURL = "https://api.moonshot.cn/v1/"
		case string(ProviderDeepSeek):
			config.BaseURL = "https://api.deepseek.com/v1/"
		default:
			return nil, fmt.Errorf("unsupported provider: %s", cfg.Provider)
		}
	} else {
		config.BaseURL = cfg.BaseURL
	}

	cfg.Provider = ProviderType(strings.ToLower(string(cfg.Provider)))
	mode := cfg.reasoningMode()
	value := cfg.ReasoningLevels()[cfg.ReasoningLevel]
	if value == "" && ValidReasoningLevel(cfg.ReasoningLevel) {
		value = cfg.ReasoningLevel
	}
	config.HTTPClient = reasoningHTTPClient{
		next: config.HTTPClient, provider: cfg.Provider, mode: mode, value: value,
	}
	config.HTTPClient = cacheUsageHTTPClient{next: config.HTTPClient}

	client := &Client{
		client:         openai.NewClientWithConfig(config),
		model:          cfg.Model,
		reasoningMode:  mode,
		reasoningValue: value,
		reasoningLevel: cfg.ReasoningLevel,
		openAIReasoningParams: mode == reasoningOpenAI || cfg.Provider == ProviderOpenAI && cfg.nativeEndpoint() &&
			(strings.HasPrefix(cfg.Model, "gpt-5") || strings.HasPrefix(cfg.Model, "o1") ||
				strings.HasPrefix(cfg.Model, "o3") || strings.HasPrefix(cfg.Model, "o4")),
	}
	if mode == reasoningDeepSeek || mode == reasoningKimi || mode == reasoningDashScopeKimi {
		client.reasoningSource = string(cfg.Provider) + "/" + cfg.Model
	}
	return client, nil
}

// ListModels returns the unique model IDs advertised by the provider.
func (c *Client) ListModels(ctx context.Context) ([]string, error) {
	result, err := c.client.ListModels(ctx)
	if err != nil {
		return nil, err
	}
	models := make([]string, 0, len(result.Models))
	for _, model := range result.Models {
		if id := strings.TrimSpace(model.ID); id != "" {
			models = append(models, id)
		}
	}
	slices.Sort(models)
	return slices.Compact(models), nil
}

// NewConversation 创建会话
func (c *Client) NewConversation() *Conversation {
	return &Conversation{
		client:         c,
		CurrentMsg:     NewMessageBuilder(), // 初始化一个空的构建器
		MaxHistory:     0,
		RequestOptions: DefaultOptions(),
	}
}

// NewBudgetConversation creates a session with on-demand history compaction.
func (c *Client) NewBudgetConversation() *BudgetConversation {
	return NewBudgetConversation(c.NewConversation())
}

// NewWindowConversation creates a window conversation with no history sent by default.
func (c *Client) NewWindowConversation() *WindowConversation {
	base := c.NewConversation()
	return &WindowConversation{Conversation: base}
}
