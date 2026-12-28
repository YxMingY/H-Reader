package llmkit

import (
	"context"
	"regexp"
	"strings"

	openai "github.com/sashabaranov/go-openai"
)

type reasoningMode int

const (
	reasoningGeneric reasoningMode = iota
	reasoningOpenAI
	reasoningDeepSeek
	reasoningKimi
	reasoningGLM
	reasoningGLMMaxOnly
	reasoningDashScopeDeepSeek
	reasoningDashScopeKimi
	reasoningDashScopeXHigh
	reasoningDashScopeQwen4
	reasoningQwenBudget
)

var modelSnapshot = regexp.MustCompile(`-\d{4}-\d{2}-\d{2}$`)

// Apply known request adaptations at native endpoints. Gateways and models
// without an adaptation receive the generic reasoning_effort field.
func (cfg Config) reasoningMode() reasoningMode {
	if !cfg.nativeEndpoint() {
		return reasoningGeneric
	}
	switch cfg.Provider {
	case ProviderOpenAI:
		switch modelSnapshot.ReplaceAllString(cfg.Model, "") {
		case "o1", "o3", "o3-mini", "o4-mini", "gpt-5", "gpt-5-mini", "gpt-5-nano",
			"gpt-5.1", "gpt-5.2":
			return reasoningOpenAI
		}
	case ProviderDeepSeek:
		switch cfg.Model {
		case "deepseek-flash", "deepseek-v4-pro":
			return reasoningDeepSeek
		}
	case ProviderZhipu, "glm":
		switch cfg.Model {
		case "glm-5.3", "glm-5.4":
			return reasoningGLM
		case "glm-5.3-flash", "glm-5.3-flashx", "glm-5.3-flashx-legal":
			return reasoningGLMMaxOnly
		}
	case ProviderMoonshot:
		if cfg.Model == "kimi-k3.1-pro" {
			return reasoningKimi
		}
	case ProviderAliyun:
		switch cfg.Model {
		case "qwen4-max":
			return reasoningDashScopeQwen4
		case "deepseek-v4.1-flash", "deepseek-v4.1-flash-1017", "glm-5.3":
			return reasoningDashScopeDeepSeek
		case "kimi-k3.1-pro":
			return reasoningDashScopeKimi
		case "qwen3.8-flash", "qwen3.8-max-0902":
			return reasoningDashScopeXHigh
		case "qwen3.7-plus":
			return reasoningQwenBudget
		}
	}
	return reasoningGeneric
}

func (cfg Config) nativeEndpoint() bool {
	if cfg.BaseURL == "" {
		return true
	}
	base := strings.TrimRight(cfg.BaseURL, "/")
	switch cfg.Provider {
	case ProviderOpenAI:
		return base == "https://api.openai.com/v1"
	case ProviderDeepSeek:
		return base == "https://api.deepseek.com" || base == "https://api.deepseek.com/v1"
	case ProviderZhipu, "glm":
		return base == "https://open.bigmodel.cn/api/paas/v4"
	case ProviderMoonshot:
		return base == "https://api.moonshot.cn/v1" || base == "https://api.moonshot.ai/v1"
	case ProviderAliyun:
		return base == "https://dashscope.aliyuncs.com/compatible-mode/v1" ||
			base == "https://dashscope-intl.aliyuncs.com/compatible-mode/v1"
	}
	return false
}

// ValidReasoningLevel validates the app setting independently of the provider.
func ValidReasoningLevel(level string) bool {
	switch level {
	case "", "off", "low", "medium", "high":
		return true
	default:
		return false
	}
}

// ReasoningLevels returns known mappings for this model. A missing mapping
// uses the generic reasoning_effort value; it does not disable the setting.
func (cfg Config) ReasoningLevels() map[string]string {
	switch cfg.reasoningMode() {
	case reasoningOpenAI, reasoningDashScopeKimi:
		return map[string]string{"low": "low", "medium": "medium", "high": "high"}
	case reasoningDeepSeek, reasoningKimi, reasoningGLM, reasoningDashScopeDeepSeek:
		return map[string]string{"low": "low", "medium": "high", "high": "max"}
	case reasoningGLMMaxOnly:
		return map[string]string{"high": "max"}
	case reasoningDashScopeQwen4:
		return map[string]string{"low": "low", "medium": "high", "high": "xhigh"}
	case reasoningDashScopeXHigh:
		return map[string]string{"low": "low", "medium": "medium", "high": "xhigh"}
	case reasoningQwenBudget:
		return map[string]string{"low": "512", "medium": "1024", "high": "2048"}
	default:
		return nil
	}
}

type defaultReasoningKey struct{}

// WithDefaultReasoning keeps background requests, such as title generation,
// independent of the answer setting.
func WithDefaultReasoning(ctx context.Context) context.Context {
	return context.WithValue(ctx, defaultReasoningKey{}, true)
}

func isSummaryRequest(ctx context.Context) bool {
	return ctx.Value(summaryRequestKey{}) == true
}

func usesDefaultReasoning(ctx context.Context) bool {
	return isSummaryRequest(ctx) || ctx.Value(defaultReasoningKey{}) == true
}

func (c *Client) prepareRequest(ctx context.Context, req openai.ChatCompletionRequest) openai.ChatCompletionRequest {
	// The SDK validates these families before issuing HTTP, including when
	// the user leaves the reasoning level at the model default.
	if c.openAIReasoningParams {
		req.MaxCompletionTokens, req.MaxTokens = req.MaxTokens, 0
		req.Temperature, req.TopP = 0, 0
	}
	if !usesDefaultReasoning(ctx) && c.reasoningMode != reasoningQwenBudget {
		if c.reasoningLevel == "off" {
			if c.reasoningMode == reasoningGeneric || c.reasoningMode == reasoningOpenAI || c.reasoningMode == reasoningKimi {
				req.ReasoningEffort = "none"
			}
			return req
		}
		req.ReasoningEffort = c.reasoningValue
		if c.reasoningMode == reasoningKimi && c.reasoningValue != "" {
			req.Temperature, req.TopP = 0, 0
		}
	}
	return req
}

// AnswerMaxTokens reserves room when reasoning and reply share a token limit.
func (c *Client) AnswerMaxTokens(base int) int {
	if c == nil || c.reasoningLevel == "off" || c.reasoningValue == "" || c.reasoningMode == reasoningQwenBudget ||
		(c.reasoningMode == reasoningGeneric && !c.openAIReasoningParams) {
		return base
	}
	reserve := 16_384
	switch c.reasoningLevel {
	case "low":
		reserve = 8192
	case "medium":
		reserve = 12_288
	}
	return max(base, reserve)
}

func (c *Client) streamReasoning(ctx context.Context) bool {
	if usesDefaultReasoning(ctx) || c.reasoningLevel == "off" || c.reasoningValue == "" {
		return false
	}
	switch c.reasoningMode {
	case reasoningDashScopeDeepSeek, reasoningDashScopeKimi, reasoningDashScopeXHigh, reasoningDashScopeQwen4, reasoningQwenBudget:
		return true
	default:
		return false
	}
}
