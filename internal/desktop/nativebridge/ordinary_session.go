package nativebridge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"

	"otto/internal/adoption"
	"otto/internal/auth"
	"otto/internal/desktop/bridge"
)

type ordinarySessionPolicy struct {
	Version      int    `json:"version"`
	UserID       string `json:"user_id"`
	SourceOrigin string `json:"source_origin"`
}
type ordinarySessionApproval struct {
	Version         int    `json:"version"`
	Generation      string `json:"generation"`
	UserID          string `json:"user_id"`
	RecordIndex     int    `json:"record_index"`
	TokenSHA256     string `json:"token_sha256"`
	SourceOrigin    string `json:"source_origin"`
	TargetAPIOrigin string `json:"target_api_origin"`
	EnvelopeSHA256  string `json:"envelope_sha256"`
	Lease           string `json:"lease"`
	TargetStoreID   string `json:"target_store_id"`
}

// There is no new page command or boolean startup capability. Only the existing
// selected envelope, opaque Prepared and current native store/frame lease can
// produce this private, per-record Begin metadata. Default no-opt-in behavior
// remains unchanged, including the generic planner's authentication exclusions.
func (c *ContinuityCoordinator) validateOrdinarySession(ctx context.Context) (*ordinarySessionApproval, error) {
	c.mu.Lock()
	selected := c.selection
	prepared := c.prepared
	c.mu.Unlock()
	if selected == nil {
		return nil, nil
	}
	var authority struct {
		IDs    map[string][]string `json:"ids"`
		Policy json.RawMessage     `json:"ordinary_session"`
	}
	if json.Unmarshal(selected.Authority, &authority) != nil {
		return nil, bridge.ErrUnavailable
	}
	if len(authority.Policy) == 0 {
		return nil, nil
	}
	if prepared == nil {
		return nil, bridge.ErrUnavailable
	}
	var policy ordinarySessionPolicy
	decoder := json.NewDecoder(bytes.NewReader(authority.Policy))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&policy) != nil || decoder.Decode(new(any)) != io.EOF || policy.Version != 1 || policy.UserID == "" || policy.SourceOrigin != selected.SourceOrigin {
		return nil, bridge.ErrUnavailable
	}
	switch policy.SourceOrigin {
	case "tauri://localhost", "https://tauri.localhost", "https://tauri.localhost:8443":
	default:
		return nil, bridge.ErrUnavailable
	}
	known := false
	for _, user := range authority.IDs["users"] {
		if user == policy.UserID {
			known = true
		}
	}
	if !known {
		return nil, bridge.ErrUnavailable
	}
	fresh, err := prepared.ContinuitySelection()
	if err != nil || !sameOrdinarySessionSelection(fresh, *selected) {
		return nil, bridge.ErrUnavailable
	}
	var envelope struct {
		Generation string            `json:"generation"`
		Records    []json.RawMessage `json:"records"`
	}
	if json.Unmarshal([]byte(selected.EnvelopeJSON), &envelope) != nil || envelope.Generation != selected.Generation || envelope.Records == nil {
		return nil, bridge.ErrUnavailable
	}
	index := -1
	var token string
	for i, raw := range envelope.Records {
		var record map[string]json.RawMessage
		if json.Unmarshal(raw, &record) != nil {
			return nil, bridge.ErrUnavailable
		}
		var key string
		if json.Unmarshal(record["key"], &key) != nil {
			return nil, bridge.ErrUnavailable
		}
		if key != "otto_token" {
			continue
		}
		if index != -1 {
			return nil, bridge.ErrUnavailable
		}
		for field := range record {
			if field != "key" && field != "storage" && field != "value" && field != "group" {
				return nil, bridge.ErrUnavailable
			}
		}
		var storage, group string
		if json.Unmarshal(record["storage"], &storage) != nil || storage != "localStorage" || json.Unmarshal(record["value"], &token) != nil || token == "" || len(token) > 256 {
			return nil, bridge.ErrUnavailable
		}
		if rawGroup, present := record["group"]; present && (json.Unmarshal(rawGroup, &group) != nil || group != "ordinary_session") {
			return nil, bridge.ErrUnavailable
		}
		index = i
	}
	if index < 0 {
		return nil, bridge.ErrUnavailable
	}
	pin, err := prepared.InitialCopiedDatabasePin(ctx)
	if err != nil {
		return nil, bridge.ErrUnavailable
	}
	if err := auth.ValidateCopiedInteractiveSession(ctx, pin.Path, pin.SHA256, token, policy.UserID); err != nil {
		return nil, bridge.ErrUnavailable
	}
	// Recheck the same opaque profile/generation after the actual database read.
	fresh, err = prepared.ContinuitySelection()
	if err != nil || !sameOrdinarySessionSelection(fresh, *selected) {
		return nil, bridge.ErrUnavailable
	}
	sum := sha256.Sum256([]byte(token))
	return &ordinarySessionApproval{Version: 1, Generation: selected.Generation, UserID: policy.UserID, RecordIndex: index, TokenSHA256: hex.EncodeToString(sum[:]), SourceOrigin: policy.SourceOrigin, TargetAPIOrigin: selected.TargetAPIOrigin, EnvelopeSHA256: selected.EnvelopeSHA256}, nil
}
func sameOrdinarySessionSelection(a, b adoption.HostSelection) bool {
	return a.ContinuityVersion == b.ContinuityVersion && a.IndexedDBSHA256 == b.IndexedDBSHA256 && a.Generation == b.Generation && a.EnvelopeSHA256 == b.EnvelopeSHA256 && a.TypedPlanSHA256 == b.TypedPlanSHA256 && a.EnvelopeJSON == b.EnvelopeJSON && bytes.Equal(a.Authority, b.Authority) && a.ProfileIdentity == b.ProfileIdentity && a.OwnerUID == b.OwnerUID && a.SourceOrigin == b.SourceOrigin && a.TargetOrigin == b.TargetOrigin && a.SourceAPIOrigin == b.SourceAPIOrigin && a.TargetAPIOrigin == b.TargetAPIOrigin
}
