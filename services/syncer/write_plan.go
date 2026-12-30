package syncer

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"hreader/services/config"
	"hreader/services/database"
	"hreader/services/exchange"
	"hreader/services/network"
)

// Transport capabilities predate native chat trees. Version the plan RPC
// separately: an older peer must never accept a tree as a linear transcript.
// The same version is covered by writeProof and persisted with staged rounds.
const treePlanRPC = "write.plan.v3"
const writeProtocol = 3

const writePreviewTTL = 10 * time.Minute
const maxWritePreviews = 4

var errInvalidConfirmation = errors.New("同步确认与本轮预览不符")

// writeOffer names an immutable comparison in the initiator's orientation.
type writeOffer struct {
	Protocol                                    int
	ID, Scope, Generation, Initiator, Responder string
	SourceVersion, TargetVersion, Common        string
	Source, Target                              summary
	Groups                                      []string
	Full                                        bool
	SourceConfiguration                         map[string]bool
	DeferredSessions                            []string                    `json:",omitempty"`
	Automatic                                   string                      `json:",omitempty"`
	DefaultSync                                 *database.SyncDefaultIntent `json:",omitempty"`
}

type writeRequest struct {
	Offer         writeOffer
	Choices       map[string]exchange.Choice
	ChoiceChanges map[string]database.Change
}

type writePreview struct {
	channel     *network.Channel
	created     time.Time
	offer       writeOffer
	a, b        groups
	options     exchange.Options
	allowed     map[string]bool
	confirmed   *writeRequest
	defaultSync *database.SyncDefaultIntent
	automatic   bool
}

type preparedWrite struct {
	offer          writeOffer
	manifest       string
	local, peer    exchange.State
	sizes          map[string]int64
	options        exchange.Options
	plan           exchange.Plan
	reverse        bool
	sharedChoices  bool
	reservation    context.Context
	created        time.Time
	channel        *network.Channel
	credentials    credentialSources
	outgoingKeys   map[string]bool
	outgoingAssets map[string]int64
	pendingConfigs *[]database.SyncPendingConfig
	deferred       database.DeferredRecords
}

func timeSinceExpired(p preparedWrite) bool { return time.Since(p.created) >= writePreviewTTL }

func writeProof(request writeRequest) string {
	b, _ := json.Marshal(request)
	return digest(b)
}

func (s *Service) rememberWritePreview(ctx context.Context, ch *network.Channel, preview *Preview, local, remote groups, incr *incrementalPlan, options exchange.Options, automatic bool, activity *activityVersion) {
	if ch.WriteVersion() == 0 || ctx.Err() != nil {
		return
	}
	self, peer := ch.PeerIdentities()
	id := uuid.NewString()
	offer := writeOffer{
		Protocol: writeProtocol,
		ID:       id, Scope: database.FullSyncScope, Generation: ch.PairingGeneration(), Initiator: self, Responder: peer,
		SourceVersion: preview.LocalVersion, TargetVersion: preview.RemoteVersion,
		Source: local.summary(), Target: remote.summary(), SourceConfiguration: options.LocalSettings, Full: true,
	}
	if incr != nil {
		offer.Common, offer.Groups, offer.Full = incr.common, incr.groups, incr.full
	}
	a, _, aErr := local.unpack()
	b, _, bErr := remote.unpack()
	if aErr != nil || bErr != nil {
		return
	}
	if automatic && activity != nil {
		offer.DeferredSessions = deferredSessions(a, b, append(activity.Answering, answerDigests()...))
	}
	aliases := choiceAliases(a, b)
	allowed := map[string]bool{}
	for _, conflict := range preview.Local.KeyConflicts {
		allowed[conflict.ProfileID] = true
	}
	for _, conflict := range preview.Remote.KeyConflicts {
		allowed[choiceID(conflict.ProfileID, aliases)] = true
	}
	var intent *database.SyncDefaultIntent
	if !automatic && ch.AutoAllowed() && defaultSyncCapable(ch) {
		if local, peer, err := coordinateDefaultSync(ctx, ch); err == nil && local.LocalClose == peer.PeerClose && local.PeerClose == peer.LocalClose && !defaultSyncAgreed(local, peer) {
			intent = &database.SyncDefaultIntent{SourceClose: local.LocalClose, TargetClose: local.PeerClose}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.writePreviews == nil {
		s.writePreviews = make(map[string]writePreview)
	}
	for key, prior := range s.writePreviews {
		if automatic && !prior.automatic && prior.channel == ch && time.Since(prior.created) < writePreviewTTL {
			return
		}
		if prior.channel == ch || time.Since(prior.created) >= writePreviewTTL {
			delete(s.writePreviews, key)
		}
	}
	for len(s.writePreviews) >= maxWritePreviews {
		var oldest string
		for key, entry := range s.writePreviews {
			if oldest == "" || entry.created.Before(s.writePreviews[oldest].created) {
				oldest = key
			}
		}
		delete(s.writePreviews, oldest)
	}
	s.writePreviews[id] = writePreview{channel: ch, created: time.Now(), offer: offer, a: local, b: remote, options: options, allowed: allowed, defaultSync: intent, automatic: automatic}
	preview.Confirmation = id
	preview.DefaultSyncAvailable = intent != nil
	preview.ChoiceProfiles = slices.Sorted(maps.Keys(allowed))
	preview.ChoiceDetails = describeChoices(a, b, aliases, preview.ChoiceProfiles)
}

func (s *Service) discardChannelPreviews(ch *network.Channel) {
	s.mu.Lock()
	defer s.mu.Unlock()
	maps.DeleteFunc(s.writePreviews, func(_ string, p writePreview) bool { return p.channel == ch })
}

func (s *Service) hasManualWritePreview(ch *network.Channel) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, preview := range s.writePreviews {
		if preview.channel == ch && !preview.automatic && time.Since(preview.created) < writePreviewTTL {
			return true
		}
	}
	return false
}

func (s *Service) CancelWritePreview(ch *network.Channel, id string) {
	s.mu.Lock()
	preview := s.writePreviews[id]
	if preview.channel == ch {
		delete(s.writePreviews, id)
	}
	s.mu.Unlock()
	if preview.channel == ch && !preview.automatic && s.automatic != nil {
		s.automatic.manualReleased(ch)
	}
}

func validateChoices(allowed map[string]bool, selected map[string]exchange.Choice) error {
	if len(allowed) != len(selected) {
		return errInvalidConfirmation
	}
	for p, choice := range selected {
		if !allowed[p] || choice != exchange.Local && choice != exchange.Other {
			return errInvalidConfirmation
		}
	}
	return nil
}

func (s *Service) prepareWrite(ctx context.Context, ch *network.Channel, id string, choices map[string]exchange.Choice, enableDefault bool, permission ...string) (preparedWrite, error) {
	if ch.WriteVersion() == 0 {
		return preparedWrite{}, network.ErrSyncWriteUnavailable
	}
	s.mu.Lock()
	preview, found := s.writePreviews[id]
	s.mu.Unlock()
	if !found || preview.channel != ch || time.Since(preview.created) >= writePreviewTTL {
		return preparedWrite{}, errInvalidConfirmation
	}
	var automatic string
	if len(permission) > 0 {
		automatic = permission[0]
	}
	if preview.automatic != (automatic != "") {
		return preparedWrite{}, errInvalidConfirmation
	}
	if !preview.automatic {
		if err := validateChoices(preview.allowed, choices); err != nil {
			return preparedWrite{}, err
		}
	}
	request := writeRequest{Offer: preview.offer, Choices: choices}
	request.Offer.Automatic = automatic
	if enableDefault {
		if !ch.AutoAllowed() {
			return preparedWrite{}, errDefaultSyncUnavailable
		}
		local, peer, err := coordinateDefaultSync(ctx, ch)
		if err != nil || local.LocalClose != peer.PeerClose || local.PeerClose != peer.LocalClose {
			return preparedWrite{}, database.ErrPreviewStale
		}
		// An ordinary manual sync must keep an existing agreement without
		// issuing another opt-in. A new agreement needs the preview's counters.
		if preview.defaultSync == nil {
			if !defaultSyncAgreed(local, peer) {
				return preparedWrite{}, errDefaultSyncUnavailable
			}
		} else {
			if local.LocalClose != preview.defaultSync.SourceClose || peer.LocalClose != preview.defaultSync.TargetClose {
				return preparedWrite{}, database.ErrPreviewStale
			}
			request.Offer.DefaultSync = preview.defaultSync
		}
	}
	if preview.confirmed != nil && maps.Equal(preview.confirmed.Choices, choices) && preview.confirmed.Offer.DefaultSync == request.Offer.DefaultSync && preview.confirmed.Offer.Automatic == automatic {
		request = *preview.confirmed
	} else {

		a, _, err := preview.a.unpack()
		if err != nil {
			return preparedWrite{}, err
		}
		b, _, err := preview.b.unpack()
		if err != nil {
			return preparedWrite{}, err
		}
		request.ChoiceChanges, err = database.NewSyncChoiceVersions(ctx, preview.offer.SourceVersion, sharedChoiceKeys(a, b, choices))
		if err != nil {
			return preparedWrite{}, err
		}
		s.mu.Lock()
		if current, ok := s.writePreviews[id]; ok && current.channel == ch {
			request.Choices = maps.Clone(choices)
			current.confirmed = &request
			s.writePreviews[id] = current
		}
		s.mu.Unlock()
	}
	p, err := makeWritePlan(ctx, ch, request, preview.a, preview.b, preview.options, false)
	if err != nil {
		return preparedWrite{}, err
	}
	if err = requireWriteVersion(ctx, request.Offer.SourceVersion); err != nil {
		return preparedWrite{}, err
	}
	var receipt string
	if err = ch.Call(ctx, treePlanRPC, request, &receipt); err != nil {
		return preparedWrite{}, err
	}
	if receipt != p.manifest {
		return preparedWrite{}, errInvalidConfirmation
	}
	if err = requireWriteVersion(ctx, request.Offer.SourceVersion); err != nil {
		return preparedWrite{}, err
	}
	return p, s.rememberPrepared(p)
}

func requireWriteVersion(ctx context.Context, expected string) error {
	current, err := database.CurrentVersion(ctx)
	if err == nil && current.String() != expected {
		return database.ErrPreviewStale
	}
	return err
}

func validWriteSummary(manifest summary, selected []string, full bool) bool {
	if len(manifest) > maxRoundRecords {
		return false
	}
	allowed := make(map[string]bool, len(selected))
	for _, name := range selected {
		allowed[name] = true
	}
	names := make([]string, 0, len(manifest))
	for name, hash := range manifest {
		if !validDigest(hash, 32) || !full && !allowed[name] {
			return false
		}
		names = append(names, name)
	}
	return validGroups(names)
}

func (o writeOffer) validFor(ch *network.Channel) bool {
	local, peer := ch.PeerIdentities()
	_, err := uuid.Parse(o.ID)
	return err == nil && o.Protocol == writeProtocol && o.Initiator == peer && o.Responder == local &&
		o.Scope == database.FullSyncScope && o.Generation == ch.PairingGeneration() &&
		len(o.SourceVersion) <= 512 && len(o.TargetVersion) <= 512 && len(o.Common) <= 128 &&
		validGroups(o.Groups) && validWriteSummary(o.Source, o.Groups, o.Full) && validWriteSummary(o.Target, o.Groups, o.Full)
}

func (s *Service) serveWritePlan(ctx context.Context, ch *network.Channel, request writeRequest) (string, error) {
	o := request.Offer
	reservation := ch.RemoteComparisonContext()
	if !o.validFor(ch) || reservation == nil {
		return "", errInvalidConfirmation
	}
	if len(o.DeferredSessions) > 0 && o.Automatic == "" {
		return "", errInvalidConfirmation
	}
	if o.Automatic != "" {
		if s.hasManualWritePreview(ch) {
			return "", database.ErrSyncRoundBusy
		}
		if o.DefaultSync != nil || !validDigest(o.Automatic, 32) || len(request.Choices) > 0 || len(request.ChoiceChanges) > 0 {
			return "", errInvalidConfirmation
		}
		if err := ch.WithWriteAuthorization(func() error { return requireDefaultSyncPermission(ctx, ch, o.Automatic) }); err != nil {
			return "", err
		}
	}
	if o.DefaultSync != nil {
		if !ch.AutoAllowed() || !defaultSyncCapable(ch) {
			return "", errDefaultSyncUnavailable
		}
		local, err := readDefaultSync(ctx, ch)
		if err != nil || local.LocalClose != o.DefaultSync.TargetClose || local.PeerClose != o.DefaultSync.SourceClose {
			return "", database.ErrPreviewStale
		}
	}
	version, err := database.CurrentVersion(ctx)
	if err != nil {
		return "", err
	}
	if version.String() != o.TargetVersion {
		return "", database.ErrPreviewStale
	}
	if !o.Full {
		incr, err := selectIncremental(ctx, o.Responder, o.Initiator, version)
		if err != nil {
			return "", err
		}
		if incr.Stale || incr.Fallback != "" || incr.Offer.Common == "" || incr.Offer.Common != o.Common {
			return "", database.ErrPreviewStale
		}
		for _, name := range incr.Groups {
			if !slices.Contains(o.Groups, name) {
				return "", errInvalidConfirmation
			}
		}
	}
	local := groups{}
	var options exchange.Options
	if o.Full || len(o.Groups) > 0 {
		secret := ch.KeyDigestSecret()
		local, _, err = s.cached(ctx, secret, version)
		if err != nil {
			return "", err
		}
		if !o.Full {
			local = filterGroups(local, o.Groups)
		}
		if o.Common != "" && local["settings"] != nil {
			options.LocalSettings, err = configurationMatch(ctx, network.PeerFromContext(ctx), o.Common, o.TargetVersion)
			if err != nil {
				return "", err
			}
		}
	}
	if !maps.Equal(local.summary(), o.Target) {
		return "", errInvalidConfirmation
	}
	remote, _, err := pagedGroups(ctx, ch.Call, local, o.Target, snapshotSummary{Summary: o.Source, Version: o.SourceVersion})
	if err != nil {
		return "", err
	}
	options.OtherSettings = o.SourceConfiguration
	p, err := makeWritePlan(ctx, ch, request, local, remote, options, true)
	if err != nil {
		return "", err
	}
	if err = requireWriteVersion(ctx, o.TargetVersion); err != nil {
		return "", err
	}
	p.reservation = reservation
	return p.manifest, s.rememberPrepared(p)
}

func makeWritePlan(ctx context.Context, ch *network.Channel, request writeRequest, local, remote groups, options exchange.Options, reverse bool) (preparedWrite, error) {
	options.DeferProgress = sharedReading(request.Offer.SourceVersion, request.Offer.TargetVersion)
	a, have, err := local.unpack()
	if err != nil || validateWriteRecords(a, have) != nil {
		return preparedWrite{}, errInvalidWriteRecords
	}
	b, incoming, err := remote.unpack()
	if err != nil || validateWriteRecords(b, incoming) != nil {
		return preparedWrite{}, errInvalidWriteRecords
	}
	expected := request.Offer.SourceVersion
	if reverse {
		expected = request.Offer.TargetVersion
	}
	if err := database.VerifySyncOrigins(ctx, expected, stateVersions(b)); err != nil {
		return preparedWrite{}, err
	}
	var deferred database.DeferredRecords
	if len(request.Offer.DeferredSessions) > 0 {
		deferred, err = excludeSessions(a, b, request.Offer.DeferredSessions)
		if err != nil {
			return preparedWrite{}, err
		}
	}
	inline := map[string]bool{}
	for id := range a.Chats {
		if strings.HasPrefix(id, "inline:") {
			inline[id] = true
		}
	}
	a.Ignored, err = database.ReadSyncIgnored(ctx, expected, inline)
	if err != nil {
		return preparedWrite{}, err
	}
	first, second := a, b
	if reverse {
		first, second = b, a
	}
	aliases := choiceAliases(first, second)
	automatic := request.Offer.Automatic != ""
	if !automatic {
		allowed := map[string]bool{}
		for i, dir := range []struct {
			from, to exchange.State
			settings exchange.Options
		}{
			{a, b, options},
			{b, a, exchange.Options{DeferProgress: options.DeferProgress, LocalSettings: options.OtherSettings, OtherSettings: options.LocalSettings}},
		} {
			preview, err := exchange.Merge(dir.from, dir.to, dir.settings)
			if err != nil {
				return preparedWrite{}, errInvalidWriteRecords
			}
			for _, c := range preview.Conflicts {
				id := c.ProfileID
				if (i == 0) == reverse {
					id = choiceID(id, aliases)
				}
				allowed[id] = true
			}
		}
		if err := validateChoices(allowed, request.Choices); err != nil {
			return preparedWrite{}, err
		}
	}
	options.DeferKeyConflicts = automatic
	options.Choices = directionalChoices(request.Choices, aliases, reverse)
	plan, err := exchange.Merge(a, b, options)
	if err != nil {
		return preparedWrite{}, errInvalidWriteRecords
	}
	if !automatic && len(plan.Conflicts) != 0 {
		return preparedWrite{}, errInvalidConfirmation
	}
	if err := applySharedChoices(&plan, request, sharedChoiceKeys(first, second, request.Choices)); err != nil {
		return preparedWrite{}, err
	}
	for hash, size := range incoming {
		if known, found := have[hash]; found && known != size {
			return preparedWrite{}, errInvalidWriteRecords
		}
		have[hash] = size
	}
	credentials, err := findCredentialSources(plan, a, b)
	if err != nil {
		return preparedWrite{}, err
	}
	otherOptions := exchange.Options{DeferProgress: options.DeferProgress,
		LocalSettings: options.OtherSettings, OtherSettings: options.LocalSettings,
		Choices: directionalChoices(request.Choices, aliases, !reverse), DeferKeyConflicts: automatic,
	}
	other, err := exchange.Merge(b, a, otherOptions)
	if err != nil {
		return preparedWrite{}, errInvalidWriteRecords
	}
	outgoing, err := findCredentialSources(other, b, a)
	if err != nil {
		return preparedWrite{}, err
	}
	var pending *[]database.SyncPendingConfig
	if request.Offer.Full || slices.Contains(request.Offer.Groups, "settings") {
		pending = pendingConfigurationUpdate(a, b, plan, other, aliases, reverse)
	}
	outgoingKeys := map[string]bool{}
	for _, id := range outgoing.peer {
		outgoingKeys[id] = true
	}
	return preparedWrite{
		offer: request.Offer, manifest: writeProof(request), local: a, peer: b, sizes: have,
		options: options, plan: plan, reverse: reverse, sharedChoices: len(request.ChoiceChanges) > 0, created: time.Now(), channel: ch,
		credentials: credentials, outgoingKeys: outgoingKeys, outgoingAssets: planAssets(other, have), pendingConfigs: pending, deferred: deferred,
	}, nil
}

func flipChoice(choice exchange.Choice) exchange.Choice {
	if choice == exchange.Local {
		return exchange.Other
	}
	return exchange.Local
}

// choiceAliases maps a responder's portable profile ID to the initiator's ID
// when both IDs identify the same uniquely configured supplier and endpoint.
func choiceAliases(initiator, responder exchange.State) map[string]string {
	type endpoint struct{ provider, url, key string }
	local := map[endpoint]string{}
	for key := range initiator.Records {
		if key.Entity != "settings" || !strings.HasPrefix(key.ID, profileRecord) {
			continue
		}
		id := strings.TrimPrefix(key.ID, profileRecord)
		if profile, found := getProfile(initiator.Records, id); found {
			key := initiator.Records[exchange.Key{Entity: "settings", ID: "api:key:" + id}]
			secret := key.Data
			if profile.Provider != "custom" {
				secret = ""
			}
			e := endpoint{profile.Provider, profile.BaseURL, secret}
			if _, duplicate := local[e]; duplicate {
				local[e] = ""
			} else {
				local[e] = id
			}
		}
	}
	aliases := map[string]string{}
	for key := range responder.Records {
		if key.Entity != "settings" || !strings.HasPrefix(key.ID, profileRecord) {
			continue
		}
		id := strings.TrimPrefix(key.ID, profileRecord)
		if _, exact := initiator.Records[key]; exact {
			continue
		}
		if profile, found := getProfile(responder.Records, id); found {
			key := responder.Records[exchange.Key{Entity: "settings", ID: "api:key:" + id}]
			secret := key.Data
			if profile.Provider != "custom" {
				secret = ""
			}
			if other := local[endpoint{profile.Provider, profile.BaseURL, secret}]; other != "" {
				aliases[id] = other
			}
		}
	}
	return aliases
}

func choiceID(id string, aliases map[string]string) string {
	if canonical := aliases[id]; canonical != "" {
		return canonical
	}
	return id
}

func directionalChoices(chosen map[string]exchange.Choice, aliases map[string]string, reverse bool) map[string]exchange.Choice {
	if !reverse {
		return chosen
	}
	out := map[string]exchange.Choice{}
	for id, choice := range chosen {
		out[id] = flipChoice(choice)
	}
	for id, canonical := range aliases {
		if choice, found := chosen[canonical]; found {
			out[id] = flipChoice(choice)
		}
	}
	return out
}

func stateVersions(state exchange.State) []database.Change {
	versions := make([]database.Change, 0, len(state.Records))
	for _, r := range state.Records {
		versions = append(versions, r.Version)
	}
	for _, h := range state.Chats {
		for _, m := range h.Messages {
			versions = append(versions, m.Version)
		}
		for _, r := range h.Rollbacks {
			versions = append(versions, r.Version)
		}
	}
	return versions
}

func sharedChoiceKeys(a, b exchange.State, selected map[string]exchange.Choice) []string {
	var keys []string
	for id := range selected {
		if config.IsPromptID(id) {
			keys = append(keys, id)
			continue
		}
		key := exchange.Key{Entity: "settings", ID: keyRecord + id}
		if a.Records[key].Data != "" && b.Records[key].Data != "" {
			keys = append(keys, key.ID)
		}
	}
	slices.Sort(keys)
	return keys
}

func applySharedChoices(plan *exchange.Plan, request writeRequest, keys []string) error {
	if len(request.ChoiceChanges) != len(keys) {
		return errInvalidConfirmation
	}
	source, _, _ := strings.Cut(request.Offer.SourceVersion, ":")
	ids, positions := map[string]bool{}, map[int64]bool{}
	for _, id := range keys {
		v, ok := request.ChoiceChanges[id]
		k := exchange.Key{Entity: "settings", ID: id}
		if !ok || !plan.Derived[k] || v.Record != id || v.Device != source || v.Entity != "settings" ||
			v.Operation != "update" || v.OriginSeq < 1 || !validWriteID(v.ID) || v.ChangedMS <= 0 || ids[v.ID] || positions[v.OriginSeq] {
			return errInvalidConfirmation
		}
		ids[v.ID], positions[v.OriginSeq] = true, true
		r := plan.Result.Records[k]
		r.Version = v
		plan.Result.Records[k] = r
		delete(plan.Derived, k)
	}
	return nil
}

type ChoiceDescription struct {
	Provider, LocalName, LocalEndpoint, RemoteName, RemoteEndpoint string
}

func publicEndpoint(raw string) string {
	endpoint, err := url.Parse(raw)
	if err != nil || endpoint.Host == "" {
		return ""
	}
	return (&url.URL{Scheme: endpoint.Scheme, Host: endpoint.Host, Path: endpoint.Path}).String()
}

func describeChoices(local, peer exchange.State, aliases map[string]string, ids []string) map[string]ChoiceDescription {
	remoteIDs := map[string]string{}
	for _, id := range slices.Sorted(maps.Keys(aliases)) {
		canonical := aliases[id]
		if remoteIDs[canonical] == "" {
			remoteIDs[canonical] = id
		}
	}
	result := make(map[string]ChoiceDescription, len(ids))
	for _, id := range ids {
		if config.IsPromptID(id) {
			k := exchange.Key{Entity: "settings", ID: id}
			var detail ChoiceDescription
			_ = json.Unmarshal([]byte(local.Records[k].Data), &detail.LocalName)
			_ = json.Unmarshal([]byte(peer.Records[k].Data), &detail.RemoteName)
			result[id] = detail
			continue
		}
		own, _ := getProfile(local.Records, id)
		remote, found := getProfile(peer.Records, id)
		if !found && remoteIDs[id] != "" {
			remote, _ = getProfile(peer.Records, remoteIDs[id])
		}
		name := own.Provider
		if name == "" {
			name = remote.Provider
		}
		result[id] = ChoiceDescription{Provider: name,
			LocalName: own.Name, LocalEndpoint: publicEndpoint(own.BaseURL),
			RemoteName: remote.Name, RemoteEndpoint: publicEndpoint(remote.BaseURL)}
	}
	return result
}

// Only the same active book on both devices suspends progress merging.
func sharedReading(a, b string) string {
	left, right := strings.Split(a, ":"), strings.Split(b, ":")
	if len(left) == 4 && len(right) == 4 && left[3] == right[3] && validDigest(left[3], 20) {
		return left[3]
	}
	return ""
}
