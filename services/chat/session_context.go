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
	sidebarOutputReserve   = 32_768
	minimumSidebarInput    = 4096
	minimumSidebarBudget   = minimumSidebarInput + sidebarOutputReserve
	customSidebarBudget    = 1 << 30 // internal sentinel for providers without a known context window
)

type SessionContext struct {
	ModelCapacity int  `json:"modelCapacity"` // Zero when the provider's context window is unknown.
	Unlimited     bool `json:"unlimited"`
	OutputLimit   int  `json:"outputLimit"`
	Budget        int  `json:"budget"`
	InputLimit    int  `json:"inputLimit"`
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

func maximumOutput(route apiRoute) int {
	if maximumSidebarBudget(route) == 128_000 {
		return 16_384
	}
	return maximumSidebarBudget(route) - minimumSidebarInput
}

func outputLimit(route apiRoute) int {
	output := route.output
	if output <= 0 {
		output = sidebarOutputReserve
	}
	return min(output, maximumOutput(route))
}

func effectiveSidebarBudget(route apiRoute) int {
	maximum := maximumSidebarBudget(route)
	input := route.input
	if input < minimumSidebarInput || input >= maximum {
		return maximum
	}
	return min(input+outputLimit(route), maximum)
}

func (c *ChatService) sessionContext() SessionContext {
	budget := effectiveSidebarBudget(c.sidebar)
	maximum := maximumSidebarBudget(c.sidebar)
	reserve := outputLimit(c.sidebar)
	result := SessionContext{
		Budget: budget, InputLimit: budget - reserve, OutputLimit: reserve,
		Unlimited: budget == customSidebarBudget,
	}
	if maximum != customSidebarBudget {
		result.ModelCapacity = maximum
	}
	return result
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
	configureConversationBudget(conv, c.sidebar)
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
