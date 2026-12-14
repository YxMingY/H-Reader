package syncer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"hreader/services/config"
	"hreader/services/database"
	"hreader/services/exchange"
	"hreader/services/network"
)

const (
	assetBlockBytes = 64 << 10
	maxWriteAsset   = 512 << 20
	maxWriteAssets  = 2 << 30
	profileRecord   = "api:profile:"
	keyRecord       = "api:key:"
	providersFile   = "data/providers.json"
)

var errWriteAsset = errors.New("同步附件缺失、损坏或超过传输上限")
var errWriteCredential = errors.New("同步凭据与已确认的接口或摘要不符")

type writeRef struct{ ID, Manifest string }

type assetBlock struct {
	Ref    writeRef
	Hash   string
	Offset int64
	Count  int
}

type credentialRequest struct {
	Ref writeRef
	IDs []string
}

type writeMaterial struct {
	Plan   exchange.Plan
	Files  map[string][]byte
	Assets map[string]int64
	Bytes  int64
}

func (p preparedWrite) ref() writeRef {
	return writeRef{p.offer.ID, p.manifest}
}

func (p preparedWrite) expectedVersion() string {
	if p.reverse {
		return p.offer.TargetVersion
	}
	return p.offer.SourceVersion
}

func (s *Service) rememberPrepared(p preparedWrite) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.preparedWrites == nil {
		s.preparedWrites = make(map[string]preparedWrite)
	}
	for id, prior := range s.preparedWrites {
		if timeSinceExpired(prior) || prior.reservation != nil && prior.reservation.Err() != nil {
			delete(s.preparedWrites, id)
		}
	}
	if prior, found := s.preparedWrites[p.offer.ID]; found && (prior.manifest != p.manifest || prior.channel != p.channel) {
		return errInvalidConfirmation
	}
	if _, found := s.preparedWrites[p.offer.ID]; !found && len(s.preparedWrites) >= maxWritePreviews {
		return errors.New("等待处理的同步过多")
	}
	if p.reservation != nil {
		if p.reservation.Err() != nil {
			return errInvalidConfirmation
		}
		// A retry can reuse the same preview ID and manifest. An old
		// reservation's callback must not delete that newer plan.
		id, reservation := p.offer.ID, p.reservation
		context.AfterFunc(reservation, func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.preparedWrites[id].reservation == reservation {
				delete(s.preparedWrites, id)
			}
		})
	}
	s.preparedWrites[p.offer.ID] = p
	return nil
}

func (s *Service) forgetPrepared(ref writeRef) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p, ok := s.preparedWrites[ref.ID]; ok && p.manifest == ref.Manifest {
		delete(s.preparedWrites, ref.ID)
	}
}

func (s *Service) findPrepared(ch *network.Channel, ref writeRef) (preparedWrite, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, found := s.preparedWrites[ref.ID]
	if !found || p.channel != ch || p.manifest != ref.Manifest || timeSinceExpired(p) || p.reservation != nil && p.reservation.Err() != nil {
		return preparedWrite{}, errInvalidConfirmation
	}
	return p, nil
}

func planAssets(p exchange.Plan, sizes map[string]int64) map[string]int64 {
	assets := map[string]int64{}
	for _, key := range slices.Concat(p.Added, p.Updated) {
		if key.Entity == "chat_sessions" {
			for _, hash := range p.Result.Chats[key.ID].Assets {
				assets[hash] = sizes[hash]
			}
		}
	}
	return assets
}

func assetPath(dir, hash string) string {
	return filepath.Join(dir, "assets", hash[:2], hash)
}

func openWriteAsset(path string) (*os.File, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errWriteAsset
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errWriteAsset
	}
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		_ = f.Close()
		return nil, errWriteAsset
	}
	return f, nil
}

func checkWriteAsset(dir, hash string, size int64) bool {
	f, err := openWriteAsset(assetPath(dir, hash))
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() != size || size > maxWriteAsset {
		return false
	}
	sum := sha256.New()
	n, err := io.Copy(sum, io.LimitReader(f, size+1))
	return err == nil && n == size && hex.EncodeToString(sum.Sum(nil)) == hash
}

func (s *Service) serveAsset(ctx context.Context, ch *network.Channel, req assetBlock) ([]byte, error) {
	p, err := s.findPrepared(ch, req.Ref)
	allowed := p.outgoingAssets
	if err != nil {
		// A restarted participant can still serve verified content named in
		// its original durable stage, even if it already applied its plan.
		r, err := database.LookupSyncRound(ctx, roundKey(ch, req.Ref))
		if err != nil || r.State != database.RoundPrepared && r.State != database.RoundCommitted {
			return nil, errInvalidConfirmation
		}
		d, err := readDiskWrite(r)
		if err != nil {
			return nil, err
		}
		allowed = d.OutgoingAssets
	}
	total, exists := allowed[req.Hash]
	if !exists || !validDigest(req.Hash, 32) || req.Offset < 0 || req.Offset >= total ||
		req.Count < 1 || req.Count > assetBlockBytes || int64(req.Count) > total-req.Offset {
		return nil, errWriteAsset
	}
	dir, err := database.SyncDataDirectory()
	if err != nil {
		return nil, err
	}
	f, err := openWriteAsset(assetPath(dir, req.Hash))
	if err != nil {
		return nil, errWriteAsset
	}
	defer f.Close()
	var prefix [1024]byte
	n, err := f.ReadAt(prefix[:], 0)
	if err != nil && !errors.Is(err, io.EOF) || strings.Contains(string(prefix[:n]), "%PDF-") {
		return nil, errWriteAsset
	}
	b := make([]byte, req.Count)
	if _, err := f.ReadAt(b, req.Offset); err != nil {
		return nil, errWriteAsset
	}
	return b, nil
}

func fetchAsset(ctx context.Context, ch *network.Channel, ref writeRef, dir, hash string, total int64) error {
	folder := filepath.Dir(assetPath(dir, hash))
	if err := os.MkdirAll(folder, 0700); err != nil {
		return errWriteAsset
	}
	f, err := os.CreateTemp(folder, ".sync-asset-*")
	if err != nil {
		return errWriteAsset
	}
	defer os.Remove(f.Name())
	defer f.Close()
	sum := sha256.New()
	writer := io.MultiWriter(f, sum)
	for off := int64(0); off < total; {
		n := int(min(assetBlockBytes, total-off))
		var b []byte
		if err := ch.Call(ctx, "write.asset", assetBlock{ref, hash, off, n}, &b); err != nil {
			return err
		}
		if len(b) != n || off == 0 && strings.Contains(string(b[:min(len(b), 1024)]), "%PDF-") {
			return errWriteAsset
		}
		if _, err := writer.Write(b); err != nil {
			return errWriteAsset
		}
		off += int64(n)
	}
	if hex.EncodeToString(sum.Sum(nil)) != hash || f.Sync() != nil || f.Close() != nil {
		return errWriteAsset
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	target := assetPath(dir, hash)
	if checkWriteAsset(dir, hash, total) {
		return nil
	}
	if err := os.Rename(f.Name(), target); err != nil {
		return errWriteAsset
	}
	return nil
}

func getProfile(records map[exchange.Key]exchange.Record, id string) (config.APIProfile, bool) {
	var profile config.APIProfile
	data := records[exchange.Key{Entity: "settings", ID: profileRecord + id}].Data
	if data == "" || json.Unmarshal([]byte(data), &profile) != nil {
		return config.APIProfile{}, false
	}
	return profile, true
}

func settingsChanges(p exchange.Plan) bool {
	for _, key := range slices.Concat(p.Added, p.Updated, p.Deleted) {
		if key.Entity == "settings" && strings.HasPrefix(key.ID, "api:") {
			return true
		}
	}
	return false
}

func maskedCredentialMatches(given exchange.Record, wanted exchange.Record) bool {
	return given.Data != "" && given.Data == wanted.Data
}

type credentialIndexKey struct{ provider, url, masked string }

func credentialIndex(records map[exchange.Key]exchange.Record) map[credentialIndexKey]string {
	out := make(map[credentialIndexKey]string)
	for key, record := range records {
		if key.Entity != "settings" || !strings.HasPrefix(key.ID, keyRecord) || record.Data == "" {
			continue
		}
		id := strings.TrimPrefix(key.ID, keyRecord)
		if p, ok := getProfile(records, id); ok {
			k := credentialIndexKey{p.Provider, p.BaseURL, record.Data}
			if prior, found := out[k]; !found || id < prior {
				out[k] = id
			}
		}
	}
	return out
}

type credentialSources struct {
	local, peer map[string]string // result profile ID to source profile ID
}

func findCredentialSources(plan exchange.Plan, local, peer exchange.State) (credentialSources, error) {
	result := credentialSources{local: map[string]string{}, peer: map[string]string{}}
	if !settingsChanges(plan) {
		return result, nil
	}
	self, remote := credentialIndex(local.Records), credentialIndex(peer.Records)
	for key, r := range plan.Result.Records {
		if key.Entity != "settings" || !strings.HasPrefix(key.ID, keyRecord) || r.Data == "" || r.Data == `""` {
			continue
		}
		id := strings.TrimPrefix(key.ID, keyRecord)
		profile, ok := getProfile(plan.Result.Records, id)
		if !ok {
			return result, errWriteCredential
		}
		k := credentialIndexKey{profile.Provider, profile.BaseURL, r.Data}
		if own := self[k]; own != "" {
			result.local[id] = own
		} else if source := remote[k]; source != "" {
			result.peer[id] = source
		} else {
			return result, errWriteCredential
		}
	}
	return result, nil
}

func rawCredentials(data []byte) (map[string]string, error) {
	out := map[string]string{}
	if len(data) == 0 {
		return out, nil
	}
	var cfg config.APISettings
	if json.Unmarshal(data, &cfg) != nil {
		return nil, errWriteCredential
	}
	for _, profile := range cfg.Profiles {
		b, _ := json.Marshal(profile.APIKey)
		out[profile.ID] = string(b)
	}
	return out, nil
}

func (s *Service) serveCredentials(ctx context.Context, ch *network.Channel, req credentialRequest) (map[string]string, error) {
	p, err := s.findPrepared(ch, req.Ref)
	if err != nil {
		return nil, err
	}
	if len(req.IDs) == 0 || len(req.IDs) > manifestPageRecords {
		return nil, errWriteCredential
	}
	_, files, err := database.ReadSyncFiles(ctx, p.expectedVersion())
	if err != nil {
		return nil, err
	}
	raw, err := rawCredentials(files[providersFile])
	if err != nil {
		return nil, err
	}
	secret := ch.KeyDigestSecret()
	out := map[string]string{}
	for _, id := range req.IDs {
		r := p.local.Records[exchange.Key{Entity: "settings", ID: keyRecord + id}]
		candidate := raw[id]
		if !p.outgoingKeys[id] || out[id] != "" || candidate == "" ||
			!maskedCredentialMatches(maskKey(exchange.Record{Data: candidate}, secret), r) {
			return nil, errWriteCredential
		}
		out[id] = candidate
	}
	return out, nil
}

func hydrateCredentials(ctx context.Context, p preparedWrite, files map[string][]byte) (exchange.Plan, error) {
	plan := p.plan
	if !settingsChanges(plan) {
		return plan, nil
	}
	local, err := rawCredentials(files[providersFile])
	if err != nil {
		return exchange.Plan{}, err
	}
	wanted := map[string]bool{}
	for _, id := range p.credentials.peer {
		wanted[id] = true
	}
	remote := map[string]string{}
	for ids := range slices.Chunk(slices.Sorted(maps.Keys(wanted)), manifestPageRecords) {
		var page map[string]string
		if err := p.channel.Call(ctx, "write.credentials", credentialRequest{p.ref(), ids}, &page); err != nil {
			return exchange.Plan{}, err
		}
		if len(page) != len(ids) {
			return exchange.Plan{}, errWriteCredential
		}
		for _, id := range ids {
			if page[id] == "" {
				return exchange.Plan{}, errWriteCredential
			}
			remote[id] = page[id]
		}
	}
	plan.Result.Records = maps.Clone(plan.Result.Records)
	secret := p.channel.KeyDigestSecret()
	for key, r := range p.plan.Result.Records {
		if key.Entity != "settings" || !strings.HasPrefix(key.ID, keyRecord) || r.Data == "" || r.Data == `""` {
			continue
		}
		id := strings.TrimPrefix(key.ID, keyRecord)
		raw := local[p.credentials.local[id]]
		if peerID := p.credentials.peer[id]; peerID != "" {
			raw = remote[peerID]
		}
		var parsed string
		if json.Unmarshal([]byte(raw), &parsed) != nil || !maskedCredentialMatches(maskKey(exchange.Record{Data: raw}, secret), r) {
			return exchange.Plan{}, errWriteCredential
		}
		r.Data = raw
		plan.Result.Records[key] = r
	}
	return plan, nil
}

func collectWriteMaterial(ctx context.Context, p preparedWrite) (writeMaterial, error) {
	dir, files, err := database.ReadSyncFiles(ctx, p.expectedVersion())
	if err != nil {
		return writeMaterial{}, err
	}
	m := writeMaterial{Assets: planAssets(p.plan, p.sizes)}
	for _, hash := range slices.Sorted(maps.Keys(m.Assets)) {
		size := m.Assets[hash]
		if size < 0 || size > maxWriteAsset {
			return writeMaterial{}, errWriteAsset
		}
		if checkWriteAsset(dir, hash, size) {
			continue
		}
		if size > maxWriteAssets-m.Bytes {
			return writeMaterial{}, errWriteAsset
		}
		if err := fetchAsset(ctx, p.channel, p.ref(), dir, hash, size); err != nil {
			return writeMaterial{}, err
		}
		m.Bytes += size
	}
	m.Plan, err = hydrateCredentials(ctx, p, files)
	if err != nil {
		return writeMaterial{}, err
	}
	m.Files, err = exchange.SettingsFiles(m.Plan, files, nil, false)
	if err != nil {
		return writeMaterial{}, errWriteCredential
	}
	return m, requireWriteVersion(ctx, p.expectedVersion())
}
