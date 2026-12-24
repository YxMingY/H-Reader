package config

import (
	"encoding/json"
	"errors"
	"strings"

	"hreader/services/database"
)

const (
	SidebarPromptID     = "prompts:sidebar"
	InlinePromptID      = "prompts:inline"
	LegacySidebarPrompt = "hreader.sidebarSystemPrompt"
	LegacyInlinePrompt  = "hreader.inlineSystemPrompt"
)

func IsPromptID(id string) bool { return id == SidebarPromptID || id == InlinePromptID }

type PromptSettings struct {
	Version int    `json:"version"`
	Sidebar string `json:"sidebar,omitempty"`
	Inline  string `json:"inline,omitempty"`
}

func (p PromptSettings) Validate() error {
	if p.Version != 1 {
		return errors.New("不支持的提示词配置版本")
	}
	for _, value := range []string{p.Sidebar, p.Inline} {
		if value != "" && strings.TrimSpace(value) == "" {
			return errors.New("提示词不能为空白")
		}
		if encoded, err := json.Marshal(value); err != nil || len(encoded) > 8<<20 {
			return errors.New("提示词过长")
		}
	}
	return nil
}

func (p PromptSettings) Entries() map[string]any {
	values := map[string]any{}
	if p.Sidebar != "" {
		values["sidebar"] = p.Sidebar
	}
	if p.Inline != "" {
		values["inline"] = p.Inline
	}
	return values
}

func readPrompts() (*PromptSettings, error) {
	var raw json.RawMessage
	if err := readOptional(&raw, "data", "prompts.json"); err != nil {
		return nil, err
	}
	if raw == nil {
		return nil, nil
	}
	var p PromptSettings
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	return &p, p.Validate()
}

// The versioned file, including an empty one after reset, marks migration complete.
// Track imported values with an unknown timestamp before removing the old keys.
func migratePrompts(prefs map[string]string) error {
	err := database.UpdatePrompts(func() (map[string]any, error) {
		p, err := readPrompts()
		if err != nil {
			return nil, err
		}
		if p == nil {
			p = &PromptSettings{Version: 1, Sidebar: prefs[LegacySidebarPrompt], Inline: prefs[LegacyInlinePrompt]}
			if err := p.Validate(); err != nil {
				return nil, err
			}
			if err := writeSettings(p, "data", "prompts.json"); err != nil {
				return nil, err
			}
		}
		return p.Entries(), nil
	}, nil)
	if err != nil {
		return err
	}
	delete(prefs, LegacySidebarPrompt)
	delete(prefs, LegacyInlinePrompt)
	return nil
}

type PromptService struct{}

func (*PromptService) Load() (PromptSettings, error) {
	p, err := readPrompts()
	if p == nil {
		return PromptSettings{Version: 1}, err
	}
	return *p, err
}

// Save one entry under the same lock as sync commits, preserving the other entry.
func (*PromptService) Save(entry string, value *string) (PromptSettings, error) {
	var next PromptSettings
	err := database.UpdatePrompts(func() (map[string]any, error) {
		p, err := readPrompts()
		if err != nil {
			return nil, err
		}
		if p == nil {
			p = &PromptSettings{Version: 1}
		}
		var text string
		if value != nil {
			text = *value
			if strings.TrimSpace(text) == "" {
				return nil, errors.New("提示词不能为空")
			}
		}
		switch entry {
		case "sidebar":
			p.Sidebar = text
		case "inline":
			p.Inline = text
		default:
			return nil, errors.New("未知提示词入口")
		}
		next = *p
		return p.Entries(), p.Validate()
	}, func() error { return writeSettings(next, "data", "prompts.json") })
	return next, err
}

func ReadPromptOverrides() (string, string, error) {
	p, err := (&PromptService{}).Load()
	return p.Sidebar, p.Inline, err
}
