package config

import "slices"

const acpSettingsVersion = 2

// ACP agent sources. Old configurations without a source are read as custom
// entries, preserving their IDs and session associations.
const (
	ACPAgentSourceCustom   = "custom"
	ACPAgentSourceLocal    = "local"
	ACPAgentSourceRegistry = "registry"
)

// ACPAgentConfig describes one external Agent Client Protocol program.
// Registry entries are launched from the app-managed installation identified
// by RegistryID and Version. Custom and locally connected entries are started
// with exactly Executable and Args, without a shell.
type ACPAgentConfig struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Source     string   `json:"source,omitempty"`
	RegistryID string   `json:"registry_id,omitempty"`
	Version    string   `json:"version,omitempty"`
	Executable string   `json:"executable,omitempty"`
	Args       []string `json:"args,omitempty"`
}

// AgentSource returns the normalized source for legacy entries.
func (a ACPAgentConfig) AgentSource() string {
	if a.Source == "" {
		return ACPAgentSourceCustom
	}
	return a.Source
}

// ACPSettings stores external agents and the shared default for new chats.
// An empty DefaultAgent means the built-in H-Reader agent.
type ACPSettings struct {
	Version      int              `json:"version"`
	Agents       []ACPAgentConfig `json:"agents"`
	DefaultAgent string           `json:"default_agent,omitempty"`
}

func (s ACPSettings) Agent(id string) (ACPAgentConfig, bool) {
	for _, agent := range s.Agents {
		if agent.ID == id {
			return agent, true
		}
	}
	return ACPAgentConfig{}, false
}

func (s ACPSettings) AgentByRegistry(registryID string) (ACPAgentConfig, bool) {
	for _, agent := range s.Agents {
		if agent.RegistryID == registryID && agent.AgentSource() == ACPAgentSourceRegistry {
			return agent, true
		}
	}
	return ACPAgentConfig{}, false
}

func (c *Config) ReadACPSettings() ACPSettings {
	dataMutex.Lock()
	defer dataMutex.Unlock()
	return c.copyACPSettings()
}

// UpdateACPSettings writes the whole change before publishing it to readers.
func (c *Config) UpdateACPSettings(update func(*ACPSettings) error) error {
	dataMutex.Lock()
	defer dataMutex.Unlock()
	if c.loadErr != nil {
		return c.loadErr
	}

	settings := c.copyACPSettings()
	if err := update(&settings); err != nil {
		return err
	}
	settings.Version = acpSettingsVersion
	next := *c
	next.ACP = &settings
	if err := writeSettings(next.deviceSettings(), "config", "settings.json"); err != nil {
		return err
	}
	c.ACP = next.ACP
	return nil
}

func (c *Config) copyACPSettings() ACPSettings {
	if c.ACP == nil {
		return ACPSettings{}
	}
	settings := *c.ACP
	settings.Agents = slices.Clone(c.ACP.Agents)
	for i := range settings.Agents {
		settings.Agents[i].Args = slices.Clone(settings.Agents[i].Args)
		if settings.Agents[i].Source == "" {
			settings.Agents[i].Source = ACPAgentSourceCustom
		}
	}
	return settings
}
