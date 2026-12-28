package exchange

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"hreader/services/config"
)

func hint(r Record) string {
	if r.deleted() {
		return "已删除"
	}
	var key string
	if json.Unmarshal([]byte(r.Data), &key) != nil || key == "" {
		return "未设置"
	}
	chars := []rune(key)
	if len(chars) <= 6 {
		return "••••"
	}
	return "••••" + string(chars[len(chars)-4:])
}

func same(a, b Record) bool { return a.deleted() == b.deleted() && a.Data == b.Data }

func endpoint(r Record) (string, error) {
	var profile config.APIProfile
	if r.deleted() {
		return "", nil
	}
	if err := json.Unmarshal([]byte(r.Data), &profile); err != nil {
		return "", err
	}
	return profile.Provider + "\x00" + profile.BaseURL, nil
}

func (p *Plan) settings(local, other State, opt Options) error {
	const prefix = "api:profile:"
	type supplierIdentity struct {
		endpoint string
		key      string
	}
	suppliers := map[supplierIdentity]string{}
	for k, r := range local.Records {
		if k.Entity != "settings" || !strings.HasPrefix(k.ID, prefix) || r.deleted() {
			continue
		}
		ep, err := endpoint(r)
		if err != nil {
			return err
		}
		id := strings.TrimPrefix(k.ID, prefix)
		key := local.Records[Key{"settings", "api:key:" + id}].Data
		var profile config.APIProfile
		_ = json.Unmarshal([]byte(r.Data), &profile)
		if profile.Provider != "custom" {
			key = ""
		}
		identity := supplierIdentity{endpoint: ep, key: key}
		if _, dup := suppliers[identity]; dup {
			id = ""
		} // Ambiguous legacy accounts require exact IDs.
		suppliers[identity] = id
	}
	aliases := map[string]string{}
	unresolved := map[string]bool{}
	deferred := map[string][]string{}
	keys := sorted(other.Records)
	for _, k := range keys {
		if k.Entity != "settings" || !strings.HasPrefix(k.ID, prefix) {
			continue
		}
		in := other.Records[k]
		src := strings.TrimPrefix(k.ID, prefix)
		id := src
		remoteKey, hasKey := other.Records[Key{"settings", "api:key:" + src}]
		if !hasKey && !in.deleted() {
			return fmt.Errorf("供应商缺少对应的 Key 记录")
		}
		ep, err := endpoint(in)
		if err != nil {
			return err
		}
		secret := remoteKey.Data
		var profile config.APIProfile
		_ = json.Unmarshal([]byte(in.Data), &profile)
		if profile.Provider != "custom" {
			secret = ""
		}
		identity := supplierIdentity{endpoint: ep, key: secret}
		if mapped := suppliers[identity]; mapped != "" && mapped != src {
			if _, collision := local.Records[k]; collision {
				return fmt.Errorf("供应商 ID 与已有接口冲突")
			}
			id = mapped
			aliases[src] = id
			k.ID = prefix + id
			var profile config.APIProfile
			if err = json.Unmarshal([]byte(in.Data), &profile); err != nil {
				return err
			}
			profile.ID = id
			data, _ := json.Marshal(profile)
			in.Data = string(data)
			in.Version.Record = k.ID
			remoteKey.Version.Record = "api:key:" + id
		}
		key := Key{"settings", "api:key:" + id}
		old, exists := local.Records[k]
		localKey := local.Records[key]
		if opt.OnlyNew && (exists || in.deleted()) {
			continue
		}
		if src != id {
			p.Derived[k] = true
		}
		if !exists {
			p.Result.Records[k] = in
			if hasKey {
				p.Result.Records[key] = remoteKey
			}
			continue
		}
		if in.deleted() || old.deleted() {
			if in.Version.CompareVersion(old.Version) > 0 {
				p.Result.Records[k] = in
				if hasKey {
					p.Result.Records[key] = remoteKey
				} else {
					localKey.Data = ""
					localKey.Version.Operation = "delete"
					p.Result.Records[key] = localKey
					p.Derived[key] = true
				}
			}
			continue
		}
		a, err := endpoint(old)
		if err != nil {
			return err
		}
		b, err := endpoint(in)
		if err != nil {
			return err
		}
		// A changed address and its credential are an inseparable pair.
		// Remapping an alias creates a local version. Do not generate a
		// newer copy just because the other device did the same mapping.
		if a == b && (src == id || !same(in, old)) && in.Version.CompareVersion(old.Version) > 0 {
			p.Result.Records[k] = in
		}
		if a == b && same(localKey, remoteKey) {
			continue
		}
		localSame, localKnown := opt.LocalSettings[key.ID]
		otherSame, otherKnown := opt.OtherSettings["api:key:"+src]
		if localKnown && otherKnown && localSame != otherSame {
			if localSame {
				if a != b {
					p.Result.Records[k] = in
				}
				p.Result.Records[key] = remoteKey
				if src != id {
					p.Derived[key] = true
				}
			}
			continue
		}
		if a == b && opt.Baseline != nil {
			if base, ok := opt.Baseline.Records[key]; ok {
				if same(localKey, base) {
					p.Result.Records[key] = remoteKey
					if src != id {
						p.Derived[key] = true
					}
					continue
				}
				if same(remoteKey, base) {
					continue
				}
			}
		}
		switch opt.Choices[id] {
		case Local:
		case Other:
			if a != b {
				p.Result.Records[k] = in
			}
			p.Result.Records[key] = remoteKey
		case "":
			p.Conflicts = append(p.Conflicts, Conflict{id, hint(localKey), hint(remoteKey)})
			unresolved[id] = true
			if opt.DeferKeyConflicts {
				delete(p.Derived, k)
				p.Result.Records[k] = old
				deferred[id] = []string{k.ID, key.ID}
			}
			continue
		default:
			return fmt.Errorf("无效的 API Key 选择")
		}
		p.Derived[key] = true
		if a != b {
			p.Derived[k] = true
		}
	}
	// Merge remembered settings independently of the two active selections.
	for _, k := range keys {
		key, found := strings.CutPrefix(k.ID, config.PreferencePrefix)
		if k.Entity != "settings" || !found {
			continue
		}
		scope, src, model, ok := config.ParsePreferenceKey(key)
		if !ok {
			return fmt.Errorf("无效的模型偏好标识")
		}
		in := other.Records[k]
		id := src
		if mapped := aliases[src]; mapped != "" {
			id = mapped
			k.ID = config.PreferencePrefix + scope + "/" + id + "/" + model
			in.Version.Record = k.ID
		}
		if unresolved[id] {
			if opt.DeferKeyConflicts {
				deferred[id] = append(deferred[id], k.ID)
			}
			continue
		}
		if !in.deleted() {
			var sel config.APISelection
			if json.Unmarshal([]byte(in.Data), &sel) != nil || sel.ProfileID != src || sel.Model != model {
				return fmt.Errorf("模型偏好与标识不匹配")
			}
			if src != id {
				sel.ProfileID = id
				data, _ := json.Marshal(sel)
				in.Data = string(data)
			}
		}
		old, exists := p.Result.Records[k]
		if opt.OnlyNew && (exists || in.deleted()) {
			continue
		}
		if exists {
			cmp := in.Version.CompareVersion(old.Version)
			if src != id && same(in, old) || cmp < 0 || cmp == 0 && in.Data <= old.Data {
				continue
			}
		}
		p.Result.Records[k] = in
		if src != id {
			p.Derived[k] = true
		}
	}
	for _, id := range []string{"api:inline", "api:sidebar"} {
		k := Key{"settings", id}
		old, exists := local.Records[k]
		if exists && opt.OnlyNew {
			continue
		}
		in, ok := other.Records[k]
		if !ok {
			continue
		}
		var prior config.APISelection
		if exists && !old.deleted() {
			if err := json.Unmarshal([]byte(old.Data), &prior); err != nil {
				return err
			}
		}
		localSame, localKnown := opt.LocalSettings[k.ID]
		if localKnown {
			// After a concurrent edit both devices can intentionally keep
			// different selections. Preserve them while neither has changed.
			if exists && (!localSame || opt.OtherSettings[k.ID]) {
				in = old
			}
		} else if prior.ProfileID != "" && (opt.Baseline == nil || !same(old, opt.Baseline.Records[k])) {
			in = old
		}
		if !in.deleted() {
			var sel config.APISelection
			if err := json.Unmarshal([]byte(in.Data), &sel); err != nil {
				return err
			}
			if mapped := aliases[sel.ProfileID]; mapped != "" && in != old {
				sel.ProfileID = mapped
			}
			if unresolved[sel.ProfileID] && in != old {
				if opt.DeferKeyConflicts {
					deferred[sel.ProfileID] = append(deferred[sel.ProfileID], k.ID)
				}
				continue
			}
			if sel.ProfileID != "" {
				r := p.Result.Records[Key{"settings", prefix + sel.ProfileID}]
				var profile config.APIProfile
				if r.deleted() || r.Data == "" {
					sel = config.APISelection{}
				} else if err := json.Unmarshal([]byte(r.Data), &profile); err != nil {
					return err
				} else if !slices.Contains(profile.Models, sel.Model) {
					sel.Model = ""
				}
			}
			data, _ := json.Marshal(sel)
			if exists && !old.deleted() && string(data) == old.Data {
				continue
			}
			if string(data) != in.Data {
				in.Data = string(data)
				p.Derived[k] = true
			}
		}
		p.Result.Records[k] = in
	}
	p.DeferredConfig = deferred
	return nil
}
