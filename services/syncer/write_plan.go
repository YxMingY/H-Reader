package syncer

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"
	"hreader/services/database"
	"hreader/services/exchange"
	"hreader/services/network"
)

const writePreviewTTL = 10 * time.Minute
const maxWritePreviews = 4

var errInvalidConfirmation = errors.New("同步确认与本轮预览不符")

// writeOffer names an immutable comparison in the initiator's orientation.
type writeOffer struct {
	ID, Scope, Generation, Initiator, Responder string
	SourceVersion, TargetVersion, Common        string
	Source, Target                              summary
	Groups                                      []string
	Full                                        bool
	SourceConfiguration                         map[string]bool
}

type writeRequest struct {
	Offer   writeOffer
	Choices map[string]exchange.Choice
}

type writePreview struct {
	channel *network.Channel
	created time.Time
	offer   writeOffer
	a, b    groups
	options exchange.Options
	allowed map[string]bool
}

type preparedWrite struct {
	offer       writeOffer
	manifest    string
	local, peer exchange.State
	sizes       map[string]int64
	options     exchange.Options
	plan        exchange.Plan
	reverse     bool
	created     time.Time
	channel     *network.Channel
}

func writeProof(request writeRequest) string {
	b, _ := json.Marshal(request)
	return digest(b)
}

func (s *Service) rememberWritePreview(ch *network.Channel, preview *Preview, local, remote groups, incr *incrementalPlan, options exchange.Options) {
	if ch.WriteVersion() == 0 {
		return
	}
	self, peer := ch.PeerIdentities()
	id := uuid.NewString()
	offer := writeOffer{
		ID: id, Scope: database.FullSyncScope, Generation: ch.PairingGeneration(), Initiator: self, Responder: peer,
		SourceVersion: preview.LocalVersion, TargetVersion: preview.RemoteVersion,
		Source: local.summary(), Target: remote.summary(), SourceConfiguration: options.LocalSettings, Full: true,
	}
	if incr != nil {
		offer.Common, offer.Groups, offer.Full = incr.common, incr.groups, incr.full
	}
	allowed := map[string]bool{}
	for _, direction := range []Direction{preview.Local, preview.Remote} {
		for _, conflict := range direction.KeyConflicts {
			allowed[conflict.ProfileID] = true
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.writePreviews == nil {
		s.writePreviews = make(map[string]writePreview)
	}
	for key, prior := range s.writePreviews {
		if prior.offer.Responder == peer || time.Since(prior.created) >= writePreviewTTL {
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
	s.writePreviews[id] = writePreview{channel: ch, created: time.Now(), offer: offer, a: local, b: remote, options: options, allowed: allowed}
	preview.Confirmation = id
}

func (s *Service) CancelWritePreview(ch *network.Channel, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if preview := s.writePreviews[id]; preview.channel == ch {
		delete(s.writePreviews, id)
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

func (s *Service) prepareWrite(ctx context.Context, ch *network.Channel, id string, choices map[string]exchange.Choice) (preparedWrite, error) {
	if ch.WriteVersion() == 0 {
		return preparedWrite{}, network.ErrSyncWriteUnavailable
	}
	s.mu.Lock()
	preview, found := s.writePreviews[id]
	s.mu.Unlock()
	if !found || preview.channel != ch || time.Since(preview.created) >= writePreviewTTL {
		return preparedWrite{}, errInvalidConfirmation
	}
	if err := validateChoices(preview.allowed, choices); err != nil {
		return preparedWrite{}, err
	}
	request := writeRequest{Offer: preview.offer, Choices: choices}
	p, err := makeWritePlan(ch, request, preview.a, preview.b, preview.options, false)
	if err != nil {
		return preparedWrite{}, err
	}
	if err = requireWriteVersion(ctx, request.Offer.SourceVersion); err != nil {
		return preparedWrite{}, err
	}
	var receipt string
	if err = ch.Call(ctx, "write.plan", request, &receipt); err != nil {
		return preparedWrite{}, err
	}
	if receipt != p.manifest {
		return preparedWrite{}, errInvalidConfirmation
	}
	if err = requireWriteVersion(ctx, request.Offer.SourceVersion); err != nil {
		return preparedWrite{}, err
	}
	return p, nil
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
	return err == nil && o.Initiator == peer && o.Responder == local &&
		o.Scope == database.FullSyncScope && o.Generation == ch.PairingGeneration() &&
		len(o.SourceVersion) <= 512 && len(o.TargetVersion) <= 512 && len(o.Common) <= 128 &&
		validGroups(o.Groups) && validWriteSummary(o.Source, o.Groups, o.Full) && validWriteSummary(o.Target, o.Groups, o.Full)
}

func (s *Service) serveWritePlan(ctx context.Context, ch *network.Channel, request writeRequest) (string, error) {
	o := request.Offer
	if !o.validFor(ch) || !ch.RemoteComparisonReserved() {
		return "", errInvalidConfirmation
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
	p, err := makeWritePlan(ch, request, local, remote, options, true)
	if err != nil {
		return "", err
	}
	if err = requireWriteVersion(ctx, o.TargetVersion); err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.preparedWrites == nil {
		s.preparedWrites = make(map[string]preparedWrite)
	}
	for id, prior := range s.preparedWrites {
		if time.Since(prior.created) >= writePreviewTTL {
			delete(s.preparedWrites, id)
		}
	}
	if prior, found := s.preparedWrites[o.ID]; found && (prior.manifest != p.manifest || prior.channel != ch) {
		return "", errInvalidConfirmation
	}
	if _, found := s.preparedWrites[o.ID]; !found && len(s.preparedWrites) >= maxWritePreviews {
		return "", errors.New("等待处理的同步过多")
	}
	s.preparedWrites[o.ID] = p
	return p.manifest, nil
}

func makeWritePlan(ch *network.Channel, request writeRequest, local, remote groups, options exchange.Options, reverse bool) (preparedWrite, error) {
	a, have, err := local.unpack()
	if err != nil || validateWriteRecords(a, have) != nil {
		return preparedWrite{}, errInvalidWriteRecords
	}
	b, incoming, err := remote.unpack()
	if err != nil || validateWriteRecords(b, incoming) != nil {
		return preparedWrite{}, errInvalidWriteRecords
	}
	allowed := map[string]bool{}
	for _, dir := range []struct {
		from, to exchange.State
		settings exchange.Options
	}{
		{a, b, options},
		{b, a, exchange.Options{LocalSettings: options.OtherSettings, OtherSettings: options.LocalSettings}},
	} {
		preview, err := exchange.Merge(dir.from, dir.to, dir.settings)
		if err != nil {
			return preparedWrite{}, errInvalidWriteRecords
		}
		for _, c := range preview.Conflicts {
			allowed[c.ProfileID] = true
		}
	}
	if err := validateChoices(allowed, request.Choices); err != nil {
		return preparedWrite{}, err
	}
	options.Choices = make(map[string]exchange.Choice, len(request.Choices))
	for id, choice := range request.Choices {
		if choice != exchange.Local && choice != exchange.Other {
			return preparedWrite{}, errInvalidConfirmation
		}
		if reverse {
			if choice == exchange.Local {
				choice = exchange.Other
			} else {
				choice = exchange.Local
			}
		}
		options.Choices[id] = choice
	}
	plan, err := exchange.Merge(a, b, options)
	if err != nil {
		return preparedWrite{}, errInvalidWriteRecords
	}
	if len(plan.Conflicts) != 0 {
		return preparedWrite{}, errInvalidConfirmation
	}
	for hash, size := range incoming {
		if known, found := have[hash]; found && known != size {
			return preparedWrite{}, errInvalidWriteRecords
		}
		have[hash] = size
	}
	return preparedWrite{
		offer: request.Offer, manifest: writeProof(request), local: a, peer: b, sizes: have,
		options: options, plan: plan, reverse: reverse, created: time.Now(), channel: ch,
	}, nil
}
