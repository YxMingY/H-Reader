package syncer

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"hreader/services/config"
	"hreader/services/database"
	"hreader/services/exchange"
	"hreader/services/network"
)

func pendingConfigurationUpdate(local, peer exchange.State, plan, other exchange.Plan, aliases map[string]string, reverse bool) *[]database.SyncPendingConfig {
	source, target := local, peer
	first, second := plan, other
	if reverse {
		source, target = peer, local
		first, second = other, plan
	}
	profiles := map[string]string{}
	for id := range first.DeferredConfig {
		profiles[id] = id
	}
	for id := range second.DeferredConfig {
		profiles[choiceID(id, aliases)] = id
	}
	for id := range profiles {
		for peerID, sourceID := range aliases {
			if sourceID == id {
				profiles[id] = peerID
			}
		}
	}
	configs := make([]database.SyncPendingConfig, 0, len(profiles))
	for id, opposite := range profiles {
		a, b := first.DeferredConfig[id], second.DeferredConfig[opposite]
		sourceRefs := pendingReferences(source, id, a, b)
		targetRefs := pendingReferences(target, opposite, a, b)
		item := database.SyncPendingConfig{Profile: id, PeerProfile: opposite, Local: sourceRefs, Peer: targetRefs}
		if reverse {
			item = database.SyncPendingConfig{Profile: opposite, PeerProfile: id, Local: targetRefs, Peer: sourceRefs}
		}
		configs = append(configs, item)
	}
	slices.SortFunc(configs, func(a, b database.SyncPendingConfig) int { return strings.Compare(a.Profile, b.Profile) })
	return &configs
}

func pendingReferences(state exchange.State, profile string, first, second []string) map[string]database.Change {
	refs := map[string]database.Change{}
	if config.IsPromptID(profile) {
		refs[profile] = state.Records[exchange.Key{Entity: "settings", ID: profile}].Version
		return refs
	}
	for _, id := range []string{"api:profile:" + profile, "api:key:" + profile} {
		if value, ok := state.Records[exchange.Key{Entity: "settings", ID: id}]; ok {
			refs[id] = value.Version
		}
	}
	for _, id := range slices.Concat(first, second) {
		if key, found := strings.CutPrefix(id, config.PreferencePrefix); found {
			scope, _, model, ok := config.ParsePreferenceKey(key)
			localID := config.PreferencePrefix + scope + "/" + profile + "/" + model
			if r, exists := state.Records[exchange.Key{Entity: "settings", ID: localID}]; ok && exists {
				refs[localID] = r.Version
			}
		}
	}
	for _, id := range []string{"api:inline", "api:sidebar"} {
		if !slices.Contains(first, id) && !slices.Contains(second, id) {
			continue
		}
		record := state.Records[exchange.Key{Entity: "settings", ID: id}]
		var selection config.APISelection
		if json.Unmarshal([]byte(record.Data), &selection) == nil && selection.ProfileID == profile {
			refs[id] = record.Version
		}
	}
	return refs
}

// automaticWrite is an internal entry point. The scheduler can call it only
// after coordination; it also rechecks consent before comparing and staging.
func (s *Service) automaticWrite(ctx context.Context, ch *network.Channel) (WriteResult, error) {
	permission, err := defaultSyncPermission(ctx, ch)
	if err != nil {
		return WriteResult{}, err
	}
	return s.automaticWriteWith(ctx, ch, permission, false, nil)
}

func (s *Service) automaticWriteWith(ctx context.Context, ch *network.Channel, permission string, onlyIncremental bool, diagnostics *Diagnostics) (WriteResult, error) {
	preview, err := s.preview(ctx, ch, true, onlyIncremental)
	if diagnostics != nil {
		*diagnostics = preview.Diagnostics
	}
	if err != nil {
		return WriteResult{}, err
	}
	if preview.Confirmation != "" {
		defer s.CancelWritePreview(ch, preview.Confirmation)
	}
	if preview.Diagnostics.Mode == "增量核对" && preview.LocalSummary == "" && preview.RemoteSummary == "" {
		result := WriteResult{}
		result.readPending(ctx, ch)
		return result, nil
	}
	if onlyIncremental && preview.LocalVersion == "" && preview.RemoteVersion == "" {
		return WriteResult{}, nil
	}
	if preview.Confirmation == "" {
		return WriteResult{}, database.ErrSyncRoundBusy
	}
	return s.confirmWrite(ctx, ch, preview.Confirmation, nil, false, permission)
}

// An unavailable count must not turn an already confirmed partial result
// into a success, or cause the caller to replay a committed write.
func (result *WriteResult) readPending(ctx context.Context, ch *network.Channel) {
	n, err := database.ReadSyncPendingCount(ctx, roundKey(ch, writeRef{}))
	result.Pending, result.PendingUnknown = n, err != nil
}
