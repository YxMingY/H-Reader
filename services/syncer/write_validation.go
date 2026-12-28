package syncer

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"hreader/llmkit"
	"hreader/services/config"
	"hreader/services/database"
	"hreader/services/exchange"
)

var errInvalidWriteRecords = errors.New("同步包含无效或超出范围的记录")

func validDigest(id string, bytes int) bool {
	if len(id) != bytes*2 || strings.ToLower(id) != id {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func validWriteID(id string) bool {
	return len(id) > 0 && len(id) <= 1024 && !strings.ContainsRune(id, 0)
}

type sourcePosition struct {
	device string
	number int64
}

// A write accepts typed operations and explicit tombstones. Group membership
// was already checked while verifying the paged snapshot.
func validateWriteRecords(state exchange.State, assets map[string]int64) error {
	ids := map[string]bool{}
	origins := map[sourcePosition]bool{}
	validateVersion := func(key exchange.Key, c database.Change) bool {
		if c.Entity != key.Entity || c.Record != key.ID {
			return false
		}
		if c.ID == "" && c.Device == "" && c.OriginSeq == 0 && c.ChangedMS == 0 && c.Operation == "" {
			// Existing profiles can have portable settings written directly to disk.
			return key.Entity == "settings"
		}
		pos := sourcePosition{c.Device, c.OriginSeq}
		if !validWriteID(c.ID) || !validWriteID(c.Device) || c.OriginSeq < 1 || c.ChangedMS < 0 ||
			ids[c.ID] || origins[pos] || c.Operation != "insert" && c.Operation != "update" && c.Operation != "delete" {
			return false
		}
		ids[c.ID], origins[pos] = true, true
		return true
	}
	object := func(data string) bool {
		return strings.HasPrefix(strings.TrimSpace(data), "{") && len(data) <= maxRecordBytes && json.Valid([]byte(data))
	}
	usedAssets := map[string]bool{}
	messageIDs := map[string]bool{}
	for key, r := range state.Records {
		deleted := r.Version.Operation == "delete"
		if !validWriteID(key.ID) || !validateVersion(key, r.Version) || deleted != (r.Data == "") {
			return errInvalidWriteRecords
		}
		if deleted && r.Version.ID == "" {
			return errInvalidWriteRecords
		}
		switch key.Entity {
		case "settings":
			if !validWriteSetting(state, key.ID, r.Data) {
				return errInvalidWriteRecords
			}
			continue
		case "books", "reading_progress":
			if !validDigest(key.ID, 20) || key.Entity == "reading_progress" && !hasWriteBook(state, key.ID, deleted) {
				return errInvalidWriteRecords
			}
			if key.Entity == "reading_progress" && !deleted {
				if _, err := exchange.ProgressViewport(r.Data); err != nil {
					return errInvalidWriteRecords
				}
				var progress struct {
					Page int
					Time string `json:"updated_at"`
				}
				if json.Unmarshal([]byte(r.Data), &progress) != nil || progress.Page < 1 || progress.Time == "" {
					return errInvalidWriteRecords
				}
			}
		case "notes", "highlights", "annotations":
			book, id, split := strings.Cut(key.ID, ":")
			if !split || !validDigest(book, 20) || !validWriteID(id) || !hasWriteBook(state, book, deleted) {
				return errInvalidWriteRecords
			}
		case "chat_sessions":
			kind, tail, split := strings.Cut(key.ID, ":")
			book, id, sessionSplit := strings.Cut(tail, ":")
			history, hasHistory := state.Chats[key.ID]
			if !split || !sessionSplit || !validWriteID(id) || kind != "chat" && kind != "inline" ||
				(book != "" || kind == "inline") && (!validDigest(book, 20) || !hasWriteBook(state, book, deleted)) || hasHistory == deleted {
				return errInvalidWriteRecords
			}
			if deleted {
				continue
			}
			var header struct {
				ID      string `json:"id"`
				Session string `json:"session_id"`
			}
			if json.Unmarshal([]byte(r.Data), &header) != nil {
				return errInvalidWriteRecords
			}
			if kind == "inline" && (header.ID != id || !object(history.Anchor)) ||
				kind == "chat" && (header.Session != id || history.Anchor != "") ||
				history.State != "" && !object(history.State) {
				return errInvalidWriteRecords
			}
			for _, item := range history.Messages {
				if item.Version.Operation == "delete" || !validWriteID(item.ID) || messageIDs[item.ID] ||
					!object(item.Data) || !validateVersion(exchange.Key{Entity: "chat_messages", ID: item.ID}, item.Version) {
					return errInvalidWriteRecords
				}
				messageIDs[item.ID] = true
			}
			sessionAssets := map[string]bool{}
			for _, asset := range history.Assets {
				if !validDigest(asset, 32) || sessionAssets[asset] {
					return errInvalidWriteRecords
				}
				if _, found := assets[asset]; !found {
					return errInvalidWriteRecords
				}
				sessionAssets[asset], usedAssets[asset] = true, true
			}
			for _, rollback := range history.Rollbacks {
				id := rollback.Version.Record
				if rollback.Cutoff < 0 || !validWriteID(id) || rollback.Version.Operation == "delete" ||
					!validateVersion(exchange.Key{Entity: "chat_rollbacks", ID: id}, rollback.Version) {
					return errInvalidWriteRecords
				}
			}
			if exchange.ValidateImages(history) != nil {
				return errInvalidWriteRecords
			}
		default:
			return errInvalidWriteRecords
		}
		if !deleted && !object(r.Data) {
			return errInvalidWriteRecords
		}
	}
	if len(usedAssets) != len(assets) || exchange.ValidateTrees(state) != nil {
		return errInvalidWriteRecords
	}
	targets := map[string]bool{}
	for fork, target := range state.Branches {
		prefix, _, found := strings.Cut(strings.TrimPrefix(fork.Session, "chat:"), ":")
		if !strings.HasPrefix(fork.Session, "chat:") || !found || !strings.HasPrefix(target, "chat:"+prefix+":") ||
			target == fork.Session || targets[target] || !validWriteID(fork.First) {
			return errInvalidWriteRecords
		}
		if _, ok := state.Chats[fork.Session]; !ok {
			return errInvalidWriteRecords
		}
		if _, ok := state.Chats[target]; !ok {
			return errInvalidWriteRecords
		}
		targets[target] = true
	}
	return nil
}

func hasWriteBook(state exchange.State, book string, tombstone bool) bool {
	r, found := state.Records[exchange.Key{Entity: "books", ID: book}]
	return found && (tombstone || r.Data != "")
}

func validWriteSetting(state exchange.State, id, data string) bool {
	if len(data) > 8<<20 {
		return false
	}
	switch {
	case id == "api:inline" || id == "api:sidebar":
		var selection config.APISelection
		return data == "" || json.Unmarshal([]byte(data), &selection) == nil
	case strings.HasPrefix(id, config.PreferencePrefix):
		_, profile, model, ok := config.ParsePreferenceKey(strings.TrimPrefix(id, config.PreferencePrefix))
		var sel config.APISelection
		return ok && (data == "" || json.Unmarshal([]byte(data), &sel) == nil && sel.ProfileID == profile && sel.Model == model &&
			sel.InputLimit >= 0 && sel.OutputLimit >= 0 && llmkit.ValidReasoningLevel(sel.ReasoningLevel))
	case config.IsPromptID(id):
		var text string
		return data == "" || json.Unmarshal([]byte(data), &text) == nil && strings.TrimSpace(text) != ""
	case id == "preferences:pdfReadingMode":
		var mode string
		return data == "" || json.Unmarshal([]byte(data), &mode) == nil
	case strings.HasPrefix(id, "api:profile:"):
		profileID := strings.TrimPrefix(id, "api:profile:")
		_, hasKey := state.Records[exchange.Key{Entity: "settings", ID: "api:key:" + profileID}]
		var profile config.APIProfile
		return validWriteID(profileID) && (data == "" || hasKey && json.Unmarshal([]byte(data), &profile) == nil &&
			profile.ID == profileID && profile.Provider != "" && profile.APIKey == "")
	case strings.HasPrefix(id, "api:key:"):
		profileID := strings.TrimPrefix(id, "api:key:")
		profile, hasProfile := state.Records[exchange.Key{Entity: "settings", ID: "api:profile:" + profileID}]
		var masked string
		return validWriteID(profileID) && (data == "" || hasProfile && profile.Data != "" &&
			json.Unmarshal([]byte(data), &masked) == nil && (masked == "" || validDigest(masked, 32)))
	default:
		return false
	}
}
