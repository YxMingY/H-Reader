package exchange

import (
	"encoding/json"
	"errors"
	"strings"
)

// Verify typed asset references against their own session, not just the ZIP.
func ValidateImages(h History) error {
	allowed := map[string]bool{}
	for _, id := range h.Assets {
		allowed[id] = true
	}
	var visit func(any) error
	visit = func(v any) error {
		switch x := v.(type) {
		case map[string]any:
			if id, ok := x["hreader_asset"].(string); ok && !allowed[id] {
				return errors.New("会话引用了未包含的附件")
			}
			for _, child := range x {
				if err := visit(child); err != nil {
					return err
				}
			}
		case []any:
			for _, child := range x {
				if err := visit(child); err != nil {
					return err
				}
			}
		}
		return nil
	}
	verify := func(data string) error {
		if !strings.Contains(data, "hreader_asset") {
			return nil
		}
		var v any
		if err := json.Unmarshal([]byte(data), &v); err != nil {
			return err
		}
		return visit(v)
	}
	for _, msg := range h.Messages {
		if err := verify(msg.Data); err != nil {
			return err
		}
	}
	return verify(h.State)
}
