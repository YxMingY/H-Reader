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
	defaultSidebarBudget   = customSidebarBudget
	legacyOutputReserve    = 4096
	sidebarOutputReserve   = 32_768
	minimumSidebarInput    = 4096
	minimumSidebarBudget   = minimumSidebarInput + sidebarOutputReserve
	customSidebarBudget    = 1 << 30 // internal sentinel for providers without a known context window
)

type SessionContext struct {
	ModelCapacity  int   `json:"modelCapacity"` // Zero when the provider's context window is unknown.
	Unlimited      bool  `json:"unlimited"`
	OutputLimit    int   `json:"outputLimit"`
	OutputOverride int   `json:"outputOverride"`
	MaxOutputLimit int   `json:"maxOutputLimit"`
	InputOverride  int   `json:"inputOverride"`
	Budget         int   `json:"budget"`
	InputLimit     int   `json:"inputLimit"`
	MinInputLimit  int   `json:"minInputLimit"`
	MaxInputLimit  int   `json:"maxInputLimit"`
	Budgets        []int `json:"budgets"`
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

func maximumOutput(route apiRoute) int {
	if maximumSidebarBudget(route) == 128_000 {
		return 16_384
	}
	return maximumSidebarBudget(route) - minimumSidebarInput
}

func outputLimit(route apiRoute, stored *storedChatSession) int {
	output := route.output
	if stored != nil && stored.OutputOverride > 0 {
		output = stored.OutputOverride
	}
	if output <= 0 {
		output = sidebarOutputReserve
	}
	return min(output, maximumOutput(route))
}

// Old sessions stored input and output as one number.
func inputOverride(route apiRoute, stored *storedChatSession) int {
	if stored == nil || stored.ContextBudget <= 0 || stored.ContextBudget > customSidebarBudget {
		return 0
	}
	previous := stored.ContextOutputReserve
	if previous <= 0 {
		if stored.ContextBudget < minimumSidebarInput+legacyOutputReserve || stored.ContextBudget > maximumSidebarBudget(route) {
			return 0
		}
		previous = route.client.AnswerMaxTokens(legacyOutputReserve)
	}
	return max(minimumSidebarInput, stored.ContextBudget-previous)
}

func effectiveSidebarBudget(route apiRoute, stored *storedChatSession) int {
	maximum := maximumSidebarBudget(route)
	input := inputOverride(route, stored)
	if input == 0 {
		input = route.input
	}
	if input < minimumSidebarInput || input >= maximum {
		return maximum
	}
	return min(input+outputLimit(route, stored), maximum)
}

func (c *ChatService) sessionContext(stored *storedChatSession) SessionContext {
	budget := effectiveSidebarBudget(c.sidebar, stored)
	maximum := maximumSidebarBudget(c.sidebar)
	reserve := outputLimit(c.sidebar, stored)
	result := SessionContext{Budget: budget, InputLimit: budget - reserve, OutputLimit: reserve, MaxOutputLimit: maximumOutput(c.sidebar),
		Unlimited: budget == customSidebarBudget, InputOverride: inputOverride(c.sidebar, stored),
		MinInputLimit: minimumSidebarInput, MaxInputLimit: maximum - reserve, Budgets: sidebarBudgets(maximum, reserve)}
	if maximum != customSidebarBudget {
		result.ModelCapacity = maximum
	}
	if stored != nil {
		result.OutputOverride = stored.OutputOverride
	}
	return result
}

func (c *ChatService) SetSessionContextBudget(scopeType, bookPath, sessionID string, budget int) (SessionContext, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.saveLimits(scopeType, bookPath, sessionID, budget, 0, true)
}

func (c *ChatService) SetSessionLimits(scopeType, bookPath, sessionID string, input, output int) (SessionContext, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.saveLimits(scopeType, bookPath, sessionID, input, output, false)
}

func (c *ChatService) saveLimits(scopeType, bookPath, sessionID string, input, output int, legacy bool) (SessionContext, error) {
	scope, err := c.resolveScope(scopeType, bookPath)
	if err != nil {
		return SessionContext{}, err
	}
	release, err := scope.session(sessionID).BeginActivity()
	if err != nil {
		return SessionContext{}, err
	}
	defer release()
	stored, err := c.loadStoredSession(scope, sessionID)
	if err != nil {
		return SessionContext{}, err
	}
	if legacy {
		output = stored.OutputOverride
		reserve := outputLimit(c.sidebar, stored)
		if input < minimumSidebarInput+reserve {
			return SessionContext{}, fmt.Errorf("输入上限至少为 %d", minimumSidebarInput)
		}
		input -= reserve
	}
	if output < 0 || output > maximumOutput(c.sidebar) {
		return SessionContext{}, fmt.Errorf("输出上限应在 1 到 %d token 之间", maximumOutput(c.sidebar))
	}
	stored.OutputOverride = output
	reserve := outputLimit(c.sidebar, stored)
	maximum := maximumSidebarBudget(c.sidebar) - reserve
	if input != 0 && (input < minimumSidebarInput || input > maximum) {
		return SessionContext{}, fmt.Errorf("输入上限应在 %d 到 %d token 之间", minimumSidebarInput, maximum)
	}
	stored.ContextBudget, stored.ContextOutputReserve = 0, 0
	if input != 0 {
		stored.ContextBudget = input + reserve
		stored.ContextOutputReserve = reserve
	}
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
	var q PDFQuestion
	if pdf != nil {
		q = *pdf
	}
	history, err := stored.requestState(&q)
	if err != nil {
		return llmkit.ContextPreview{}, err
	}
	if scope.ScopeType == chatScopeLibrary && !q.Tools {
		history = filterShelfHistory(history, nil)
	}
	if history != "" {
		if err := conv.ImportJSON(history); err != nil {
			return llmkit.ContextPreview{}, err
		}
	}
	configureConversationBudget(conv, c.sidebar, stored)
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
	q.Message = message
	if q.DocumentID == "" {
		pdf = nil
	}
	var options *llmkit.ToolStreamOptions
	if scope.ScopeType == chatScopeLibrary && q.Tools {
		conv.SetSystemPrompt(prompts.Sidebar + "\n\n" + shelfPrompt)
		q.shelf = &shelfRequest{library: scope.LibraryID}
		prepared := shelfOptions(q, "Shelf snapshot", nil)
		options = &prepared
	} else if pdf != nil {
		if err := pdf.validateSelections(); err != nil {
			return llmkit.ContextPreview{}, err
		}
		if err := pdf.validateScreenshotRegions(imageCount); err != nil {
			return llmkit.ContextPreview{}, err
		}
		q.BookPath = bookPath
		pdf = &q
		conv.SetSystemPrompt(pdfSystemPrompt(prompts.Sidebar, *pdf))
		evidence, _, _ := preparePDFQuestion(*pdf)
		prepared := pdfStreamOptions(*pdf, evidence)
		options = &prepared
	}
	conv.AddText(sidebarText(q, pdf != nil))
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
