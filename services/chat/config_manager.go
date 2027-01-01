package chat

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"hreader/llmkit"
	"hreader/services/config"
)

type APIProfileInput struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Provider string   `json:"provider"`
	BaseURL  string   `json:"baseUrl"`
	Models   []string `json:"models"`
	APIKey   string   `json:"apiKey"`
}

type APIProfileView struct {
	ID              string                       `json:"id"`
	Name            string                       `json:"name"`
	Provider        string                       `json:"provider"`
	BaseURL         string                       `json:"baseUrl"`
	Models          []string                     `json:"models"`
	HasKey          bool                         `json:"hasKey"`
	ReasoningLevels map[string]map[string]string `json:"reasoningLevels"`
}

type APISelections struct {
	Sidebar config.APISelection `json:"sidebar"`
	Inline  config.APISelection `json:"inline"`
}

type APISettingsView struct {
	Preferences map[string]config.APISelection `json:"preferences,omitempty"`
	Profiles    []APIProfileView               `json:"profiles"`
	Selections  APISelections                  `json:"selections"`
}

func (c *ChatService) GetAPISettings() APISettingsView {
	return apiSettingsView(c.config.ReadAPISettings())
}

// GetAPIProfileKey returns the saved key for a single profile being edited.
func (c *ChatService) GetAPIProfileKey(id string) (string, error) {
	profile, ok := c.config.ReadAPISettings().Profile(id)
	if !ok {
		return "", errors.New("此供应商配置已不存在，请重新打开设置")
	}
	return profile.APIKey, nil
}

// ListAPIModels queries a provider using the unsaved settings in the editor.
func (c *ChatService) ListAPIModels(ctx context.Context, input APIProfileInput) ([]string, error) {
	profile := config.APIProfile{
		Provider: strings.TrimSpace(input.Provider),
		APIKey:   strings.TrimSpace(input.APIKey),
	}
	if profile.Provider == "custom" {
		var err error
		profile.BaseURL, err = customAPIBaseURL(input.BaseURL)
		if err != nil {
			return nil, err
		}
	}
	if profile.APIKey == "" {
		return nil, errors.New("请输入该供应商的 API Key")
	}
	client, err := c.newClient(profileClientConfig(profile, ""))
	if err != nil {
		return nil, fmt.Errorf("无法使用此供应商的 API 配置：%w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	models, err := client.ListModels(ctx)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, errors.New("获取模型列表超时，请重试或手动添加模型")
	}
	if err != nil {
		return nil, errors.New("获取模型列表失败，请检查 API 地址和 Key，或手动添加模型")
	}
	return models, nil
}

func (c *ChatService) SaveAPIProfile(input APIProfileInput) (APISettingsView, error) {
	profile := config.APIProfile{
		ID: input.ID, Name: strings.TrimSpace(input.Name), Provider: strings.TrimSpace(input.Provider),
		APIKey: strings.TrimSpace(input.APIKey), Models: []string{},
	}
	if profile.Name == "" || profile.Provider == "" {
		return APISettingsView{}, errors.New("请填写配置名称和供应商")
	}
	if profile.Provider == "custom" {
		var err error
		profile.BaseURL, err = customAPIBaseURL(input.BaseURL)
		if err != nil {
			return APISettingsView{}, err
		}
	}
	for _, item := range input.Models {
		model := strings.TrimSpace(item)
		if model != "" && !slices.Contains(profile.Models, model) {
			profile.Models = append(profile.Models, model)
		}
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	err := c.config.UpdateAPISettings(func(settings *config.APISettings) error {
		index := slices.IndexFunc(settings.Profiles, func(old config.APIProfile) bool {
			return old.ID == profile.ID
		})
		if profile.ID != "" && index < 0 {
			return errors.New("此供应商配置已不存在，请重新打开设置")
		}
		sameEndpoint := index >= 0 && sameSupplier(settings.Profiles[index], profile)
		if profile.APIKey == "" && sameEndpoint {
			profile.APIKey = settings.Profiles[index].APIKey
		}
		if profile.APIKey == "" {
			return errors.New("请输入该供应商的 API Key")
		}
		if _, err := c.newClient(profileClientConfig(profile, "")); err != nil {
			return fmt.Errorf("无法使用此供应商的 API 配置：%w", err)
		}
		if index < 0 {
			profile.ID = rand.Text()
			settings.Profiles = append(settings.Profiles, profile)
		} else {
			settings.Profiles[index] = profile
			for _, selection := range []*config.APISelection{&settings.Sidebar, &settings.Inline} {
				if selection.ProfileID != profile.ID {
					continue
				}
				if !slices.Contains(profile.Models, selection.Model) {
					*selection = config.APISelection{ProfileID: profile.ID}
				}
			}
		}
		return nil
	})
	if err != nil {
		return APISettingsView{}, err
	}
	return c.refreshAPISettingsLocked(), nil
}

func (c *ChatService) DeleteAPIProfile(id string) (APISettingsView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	err := c.config.UpdateAPISettings(func(settings *config.APISettings) error {
		index := slices.IndexFunc(settings.Profiles, func(profile config.APIProfile) bool {
			return profile.ID == id
		})
		if id == "" || index < 0 {
			return errors.New("此供应商配置已不存在，请重新打开设置")
		}
		settings.Profiles = slices.Delete(settings.Profiles, index, index+1)
		for _, selection := range []*config.APISelection{&settings.Sidebar, &settings.Inline} {
			if selection.ProfileID == id {
				*selection = config.APISelection{}
			}
		}
		for key, preference := range settings.Preferences {
			if preference.ProfileID == id {
				delete(settings.Preferences, key)
			}
		}
		return nil
	})
	if err != nil {
		return APISettingsView{}, err
	}
	return c.refreshAPISettingsLocked(), nil
}

func customAPIBaseURL(input string) (string, error) {
	addr, err := url.Parse(strings.TrimSpace(input))
	if err != nil || (addr.Scheme != "http" && addr.Scheme != "https") || addr.Hostname() == "" ||
		addr.User != nil || addr.RawQuery != "" || addr.ForceQuery || addr.Fragment != "" {
		return "", errors.New("请输入完整的 HTTP 或 HTTPS API 地址，API Key 请单独填写")
	}
	addr.Host = strings.ToLower(addr.Host)
	base := strings.TrimRight(addr.String(), "/")
	return strings.TrimSuffix(base, "/chat/completions"), nil
}

func sameSupplier(a, b config.APIProfile) bool {
	return a.Provider == b.Provider && a.BaseURL == b.BaseURL
}

func (c *ChatService) SaveAPISelections(selections APISelections) (APISettingsView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	err := c.config.UpdateAPISettings(func(settings *config.APISettings) error {
		for _, selection := range []*config.APISelection{&selections.Sidebar, &selections.Inline} {
			if !llmkit.ValidReasoningLevel(selection.ReasoningLevel) {
				return errors.New("无效的思考强度")
			}
			if selection.Model == "" {
				*selection = config.APISelection{ProfileID: selection.ProfileID}
			}
			if selection.ProfileID == "" && selection.Model == "" {
				continue
			}
			profile, ok := settings.Profile(selection.ProfileID)
			if !ok || profile.APIKey == "" {
				return errors.New("请先选择已设置 API Key 的供应商")
			}
			if selection.Model == "" {
				continue
			}
			if !slices.Contains(profile.Models, selection.Model) {
				return fmt.Errorf("模型已从「%s」移除，请重新选择", profile.Name)
			}
			cfg := profileClientConfig(profile, selection.Model)
			cfg.ReasoningLevel = selection.ReasoningLevel
			route := apiRoute{config: cfg}
			if selection.OutputLimit < 0 || selection.OutputLimit > maximumOutput(route) {
				return fmt.Errorf("输出上限应在 1 到 %d token 之间", maximumOutput(route))
			}
			fallback := sidebarOutputReserve
			if selection == &selections.Inline {
				fallback = inlineMaxOutputTokens
			}
			output := selection.OutputLimit
			if output == 0 {
				output = min(fallback, maximumOutput(route))
			}
			if selection.InputLimit != 0 && (selection.InputLimit < minimumSidebarInput || selection.InputLimit > maximumSidebarBudget(route)-output) {
				return fmt.Errorf("输入上限应在 %d 到 %d token 之间", minimumSidebarInput, maximumSidebarBudget(route)-output)
			}
			if _, err := c.newClient(cfg); err != nil {
				return fmt.Errorf("无法使用 API 配置「%s」：%w", profile.Name, err)
			}
		}
		if settings.Preferences == nil {
			settings.Preferences = make(map[string]config.APISelection)
		}
		remember := func(scope string, old, next config.APISelection) {
			if old == next {
				return
			}
			// A stale active selection must not overwrite a preference synced from another device.
			key := scope + "/" + old.ProfileID + "/" + old.Model
			if _, known := settings.Preferences[key]; !known && old.Model != "" && (old.InputLimit != 0 || old.OutputLimit != 0 || old.ReasoningLevel != "") {
				settings.Preferences[key] = old
			}
			if next.Model != "" {
				settings.Preferences[scope+"/"+next.ProfileID+"/"+next.Model] = next
			}
		}
		remember("sidebar", settings.Sidebar, selections.Sidebar)
		remember("inline", settings.Inline, selections.Inline)
		settings.Sidebar, settings.Inline = selections.Sidebar, selections.Inline
		return nil
	})
	if err != nil {
		return APISettingsView{}, err
	}
	return c.refreshAPISettingsLocked(), nil
}

func apiSettingsView(settings config.APISettings) APISettingsView {
	view := APISettingsView{
		Preferences: settings.Preferences,
		Profiles:    make([]APIProfileView, 0, len(settings.Profiles)),
		Selections: APISelections{
			Sidebar: effectiveAPISelection(settings, settings.Sidebar),
			Inline:  effectiveAPISelection(settings, settings.Inline),
		},
	}
	for _, profile := range settings.Profiles {
		levels := make(map[string]map[string]string)
		for _, model := range profile.Models {
			if mappings := profileClientConfig(profile, model).ReasoningLevels(); len(mappings) > 0 {
				levels[model] = mappings
			}
		}
		view.Profiles = append(view.Profiles, APIProfileView{
			ID: profile.ID, Name: profile.Name, Provider: profile.Provider, BaseURL: profile.BaseURL,
			Models: append([]string{}, profile.Models...), HasKey: profile.APIKey != "", ReasoningLevels: levels,
		})
	}
	return view
}

// Imported settings may refer to a missing model or contain an invalid level.
func effectiveAPISelection(settings config.APISettings, selection config.APISelection) config.APISelection {
	profile, ok := settings.Profile(selection.ProfileID)
	if !ok || selection.Model == "" || !slices.Contains(profile.Models, selection.Model) ||
		!llmkit.ValidReasoningLevel(selection.ReasoningLevel) {
		selection.ReasoningLevel = ""
	}
	return selection
}

func (c *ChatService) refreshAPISettingsLocked() APISettingsView {
	settings := c.config.ReadAPISettings()
	c.applyAPISettingsLocked(settings)
	return apiSettingsView(settings)
}

func (c *ChatService) applyAPISettingsLocked(settings config.APISettings) {
	c.sidebar = c.resolveAPIRoute(settings, settings.Sidebar, c.sidebar)
	// Writers are serialized by mu. Construct the client before publishing it.
	next := c.resolveAPIRoute(settings, settings.Inline, c.inline)
	c.inlineRouteMu.Lock()
	c.inline = next
	c.inlineRouteMu.Unlock()
}

func (c *ChatService) resolveAPIRoute(settings config.APISettings, selection config.APISelection, current apiRoute) apiRoute {
	profile, ok := settings.Profile(selection.ProfileID)
	if !ok || selection.Model == "" || !slices.Contains(profile.Models, selection.Model) {
		return apiRoute{}
	}
	cfg := profileClientConfig(profile, selection.Model)
	cfg.ReasoningLevel = effectiveAPISelection(settings, selection).ReasoningLevel
	current.input, current.output = selection.InputLimit, selection.OutputLimit
	if current.id == profile.ID && current.config == cfg {
		return current
	}
	client, err := c.newClient(cfg)
	if err != nil {
		return apiRoute{}
	}
	return apiRoute{id: profile.ID, config: cfg, client: client, input: selection.InputLimit, output: selection.OutputLimit}
}

func profileClientConfig(profile config.APIProfile, model string) llmkit.Config {
	return llmkit.Config{
		Provider: llmkit.ProviderType(profile.Provider), APIKey: profile.APIKey, Model: model, BaseURL: profile.BaseURL,
	}
}
