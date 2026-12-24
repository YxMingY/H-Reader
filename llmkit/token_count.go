package llmkit

import (
	"github.com/tiktoken-go/tokenizer"
	"strings"
	"sync"
	"unicode"
)

type tokenCounter func(string) int

// The vocabularies are embedded. Load only the requested one, once per process.
func lazyCounter(encoding tokenizer.Encoding) func() tokenCounter {
	return sync.OnceValue(func() tokenCounter {
		codec, err := tokenizer.Get(encoding)
		if err != nil {
			return estimateText
		}
		return func(text string) int {
			n, err := codec.Count(text)
			if err != nil {
				return estimateText(text)
			}
			return n
		}
	})
}

var countO = lazyCounter(tokenizer.O200kBase)
var countCL = lazyCounter(tokenizer.Cl100kBase)

func modelCounter(model string) tokenCounter {
	model = strings.ToLower(model)
	for _, family := range []string{"gpt-4o", "gpt-4.1", "gpt-4.5", "gpt-5", "o1", "o3", "o4"} {
		if model == family || strings.HasPrefix(model, family+"-") || strings.HasPrefix(model, family+".") {
			return countO()
		}
	}
	if model == "gpt-4" || strings.HasPrefix(model, "gpt-4-") || strings.HasPrefix(model, "gpt-3.5-turbo") {
		return countCL()
	}
	return estimateText
}
func (c *Conversation) counter() tokenCounter {
	if c.client == nil {
		return estimateText
	}
	return modelCounter(c.client.model)
}

// Unknown models: ASCII prose, numeric runs, CJK and symbols have different densities.
func estimateText(text string) int {
	units := 0
	for _, r := range text {
		switch {
		case r >= '0' && r <= '9':
			units += 4
		case r < 128:
			units += 3
		case unicode.Is(unicode.Han, r):
			units += 12
		case r > 0xffff:
			units += 30
		default:
			units += 12
		}
	}
	return (units + 11) / 12
}

// Leave headroom for provider formatting and tokenizer differences, outside displayed input.
func safetyMargin(limit int) int { return max(0, limit/20) }
