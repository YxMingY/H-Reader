package syncer

import (
	"context"
	"encoding/json"

	"hreader/services/config"
	"hreader/services/database"
	"hreader/services/network"
)

func configurationValues(raw []byte) (map[string]string, error) {
	values := map[string]string{}
	if len(raw) == 0 {
		return values, nil
	}
	var api config.APISettings
	if err := json.Unmarshal(raw, &api); err != nil {
		return nil, err
	}
	for _, p := range api.Profiles {
		// Bind each comparison tag to both the interface and its credential.
		b, _ := json.Marshal([]string{p.Provider, p.BaseURL, p.APIKey})
		values["api:key:"+p.ID] = string(b)
	}
	for id, selection := range map[string]config.APISelection{"api:inline": api.Inline, "api:sidebar": api.Sidebar} {
		b, _ := json.Marshal(selection)
		values[id] = string(b)
	}
	return values, nil
}

func configurationMatch(ctx context.Context, pair network.AuthenticatedPair, common, version string) (map[string]bool, error) {
	cfg, err := database.ReadSyncConfiguration(ctx, pair.Local, pair.Peer, common, version)
	if err != nil {
		return nil, err
	}
	values, err := configurationValues(cfg.Providers())
	if err != nil {
		return nil, err
	}
	matches := cfg.Matches(values)
	delete(matches, database.ModelPreferencesTag)
	return matches, nil
}
