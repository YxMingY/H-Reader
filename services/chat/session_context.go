package chat

import (
	"context"
	"fmt"
	"strings"

	"hreader/llmkit"

	openai "github.com/sashabaranov/go-openai"
)

const (
	sidebarProtectedRounds = 6
	defaultSidebarBudget   = 262_144 + sidebarOutputReserve
	sidebarOutputReserve   = 4096
	minimumSidebarBudget   = 8192
	customSidebarBudget    = 1_048_576 + sidebarOutputReserve
)

type SessionContext struct {
	Budget        int   `json:"budget"`
	InputLimit    int   `json:"inputLimit"`
	MinInputLimit int   `json:"minInputLimit"`
	MaxInputLimit int   `json:"maxInputLimit"`
	Budgets       []int `json:"budgets"`
}

type ModelRequestUsage struct {
	InputTokens  *int `json:"inputTokens"`
	CachedTokens *int `json:"cachedTokens"`
}

func observeSidebarRequests(ctx context.Context, onInput func(int), usage *[]ModelRequestUsage) context.Context {
	return llmkit.WithRequestObserver(ctx, llmkit.RequestObserver{
		OnInput: onInput,
		OnUsage: func(reported *openai.Usage) {
			var result ModelRequestUsage
			if reported != nil && reported.PromptTokens > 0 {
				result.InputTokens = &reported.PromptTokens
				if details := reported.PromptTokensDetails; details != nil {
					result.CachedTokens = &details.CachedTokens
				}
			}
			*usage = append(*usage, result)
		},
	})
}

func maximumSidebarBudget(route apiRoute) int {
	baseURL := strings.TrimRight(route.config.BaseURL, "/")
	switch route.config.Provider {
	case llmkit.ProviderOpenAI:
		if baseURL == "" || baseURL == "https://api.openai.com/v1" {
			switch route.config.Model {
			case "gpt-4o", "gpt-4o-mini", "gpt-4o-2024-08-06", "gpt-4o-mini-2024-07-18":
				return 128_000
			}
		}
	case llmkit.ProviderDeepSeek:
		if baseURL == "" || baseURL == "https://api.deepseek.com" || baseURL == "https://api.deepseek.com/v1" {
			switch route.config.Model {
			case "deepseek-flash", "deepseek-v4-pro":
				return 1_048_576
			}
		}
	}
	return customSidebarBudget
}

func sidebarBudgets(maximum, outputReserve int) []int {
	var budgets []int
	for _, input := range []int{4096, 8192, 12_288, 16_384, 32_768, 65_536, 131_072, 262_144, 524_288, 1_048_576} {
		budget := input + outputReserve
		if budget <= maximum {
			budgets = append(budgets, budget)
		}
	}
	return budgets
}

func effectiveSidebarBudget(route apiRoute, saved int) int {
	if saved >= minimumSidebarBudget && saved <= maximumSidebarBudget(route) {
		minimum := minimumSidebarBudget - sidebarOutputReserve + route.client.AnswerMaxTokens(sidebarOutputReserve)
		return max(saved, minimum)
	}
	return min(defaultSidebarBudget, maximumSidebarBudget(route))
}

func (c *ChatService) sessionContext(stored *storedChatSession) SessionContext {
	budget := effectiveSidebarBudget(c.sidebar, stored.ContextBudget)
	maximum := maximumSidebarBudget(c.sidebar)
	reserve := c.sidebar.client.AnswerMaxTokens(sidebarOutputReserve)
	return SessionContext{
		Budget: budget, InputLimit: budget - reserve,
		MinInputLimit: minimumSidebarBudget - sidebarOutputReserve,
		MaxInputLimit: maximum - reserve,
		Budgets:       sidebarBudgets(maximum, reserve),
	}
}

func (c *ChatService) SetSessionContextBudget(scopeType, bookPath, sessionID string, budget int) (SessionContext, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	reserve := c.sidebar.client.AnswerMaxTokens(sidebarOutputReserve)
	minimumInput := minimumSidebarBudget - sidebarOutputReserve
	if maximum := maximumSidebarBudget(c.sidebar); budget < minimumInput+reserve || budget > maximum {
		return SessionContext{}, fmt.Errorf("输入上限应介于 %d 和 %d token 之间", minimumInput, maximum-reserve)
	}
	scope, err := c.resolveScope(scopeType, bookPath)
	if err != nil {
		return SessionContext{}, err
	}
	stored, err := c.loadStoredSession(scope, sessionID)
	if err != nil {
		return SessionContext{}, err
	}
	stored.ContextBudget = budget
	if err := c.persistSession(scope, stored); err != nil {
		return SessionContext{}, err
	}
	return c.sessionContext(stored), nil
}

// PreviewSessionQuestion estimates a draft using the same history, PDF evidence
// and tool definitions as the send path. It never requests a model response.
func (c *ChatService) PreviewSessionQuestion(scopeType, bookPath, sessionID, message string, imageCount int, pdf *PDFQuestion) (llmkit.ContextPreview, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if imageCount < 0 {
		return llmkit.ContextPreview{}, fmt.Errorf("invalid image count")
	}
	scope, err := c.resolveScope(scopeType, bookPath)
	if err != nil {
		return llmkit.ContextPreview{}, err
	}
	stored, err := c.loadStoredSession(scope, sessionID)
	if err != nil {
		return llmkit.ContextPreview{}, err
	}
	client := c.sidebar.client
	if client == nil {
		client = &llmkit.Client{}
	}
	conv := client.NewBudgetConversation()
	if stored.LLMStateJSON != "" {
		if err := conv.ImportJSON(stored.LLMStateJSON); err != nil {
			return llmkit.ContextPreview{}, err
		}
	}
	configureConversationBudget(conv, c.sidebar, effectiveSidebarBudget(c.sidebar, stored.ContextBudget))
	prompts, err := c.systemPrompts()
	if err != nil {
		return llmkit.ContextPreview{}, err
	}
	conv.SetSystemPrompt(prompts.Sidebar)
	// Image cost is fixed by llmkit's estimator; image bytes are unnecessary here.
	for i := 0; i < imageCount; i++ {
		conv.AddImageBase64("")
	}
	message = strings.TrimSpace(message)
	if message == "" && imageCount > 0 {
		message = "请解释图片"
	}
	var options *llmkit.ToolStreamOptions
	if pdf != nil {
		if err := pdf.validateSelections(); err != nil {
			return llmkit.ContextPreview{}, err
		}
		if err := pdf.validateScreenshotRegions(imageCount); err != nil {
			return llmkit.ContextPreview{}, err
		}
		pdf.BookPath = bookPath
		pdf.Message = message
		message = pdfSelectionMessage(*pdf)
		conv.SetSystemPrompt(pdfSystemPrompt(prompts.Sidebar, *pdf))
		evidence, _, _ := preparePDFQuestion(*pdf)
		prepared := pdfStreamOptions(*pdf, evidence)
		options = &prepared
	}
	conv.AddText(message)
	preview, err := conv.PreviewInput(options)
	if err == nil && pdf != nil {
		b := &preview.Breakdown
		system := min(b.System, conv.TextTokens(prompts.Sidebar))
		b.Document += b.System - system
		b.System = system
		empty := *pdf
		empty.Initial = nil
		empty.Anchor = nil
		empty.Anchors = nil
		empty.ImageRegions = nil
		base, _, _ := preparePDFQuestion(empty)
		overhead := min(b.Evidence, conv.TextTokens(base))
		b.Document += overhead
		b.Evidence -= overhead
		draft := min(b.Draft, conv.TextTokens(pdf.Message))
		b.Evidence += b.Draft - draft
		b.Draft = draft
	}
	return preview, err
}
