package adoption

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// IndexedDBBinding is archive metadata, never an authority to read a browser
// store. The document imports only the exact selected canonical payload.
type IndexedDBBinding struct {
	SourceGeneration string `json:"source_generation"`
	SnapshotJSON     string `json:"snapshot_json"`
	SnapshotSHA256   string `json:"snapshot_sha256"`
}

func envelopeIndexedDB(raw []byte, generation string) (int, *IndexedDBBinding, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return 0, nil, errRecovery
	}
	version := 0
	if value, ok := fields["version"]; ok {
		if json.Unmarshal(value, &version) != nil || (version != 1 && version != 2) {
			return 0, nil, errRecovery
		}
	}
	value, present := fields["indexed_db"]
	if !present {
		if version == 2 {
			return 0, nil, errRecovery
		}
		return 0, nil, nil // Preserve the original scalar receipt byte-for-byte.
	}
	if version != 2 || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
		return 0, nil, errRecovery
	}
	var selected IndexedDBBinding
	decoder := json.NewDecoder(bytes.NewReader(value))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&selected) != nil || selected.SourceGeneration != generation || !digestPattern.MatchString(selected.SnapshotSHA256) || selected.SnapshotJSON == "" {
		return 0, nil, errRecovery
	}
	if digest([]byte("otto-continuity-indexeddb-v1\x00"+selected.SnapshotJSON)) != selected.SnapshotSHA256 {
		return 0, nil, errRecovery
	}
	// Full product schema/UTF-16 validation belongs to the shared document codec
	// before any writes. Still reject a different wire version or missing roots
	// here; raw JSON bytes, not Go reserialization, define the bound digest.
	var snapshot map[string]json.RawMessage
	if json.Unmarshal([]byte(selected.SnapshotJSON), &snapshot) != nil || len(snapshot) != 3 {
		return 0, nil, errRecovery
	}
	var snapshotVersion int
	if json.Unmarshal(snapshot["version"], &snapshotVersion) != nil || snapshotVersion != 1 || snapshot["editor"] == nil || snapshot["clip"] == nil {
		return 0, nil, errRecovery
	}
	return 2, &selected, nil
}

func indexedDBPlanDigest(raw []byte, generation, sourceAPI, targetAPI string, selected *IndexedDBBinding) (string, error) {
	var envelope struct {
		Records []struct{ Storage, Key, Value string } `json:"records"`
	}
	if json.Unmarshal(raw, &envelope) != nil || envelope.Records == nil || selected == nil {
		return "", errRecovery
	}
	var framed strings.Builder
	framed.WriteString("otto-continuity-records-v1\x00")
	for _, record := range envelope.Records {
		key := record.Key
		if strings.HasPrefix(key, "otto_folder_shortcuts:") {
			prefix := "otto_folder_shortcuts:" + sourceAPI + ":"
			if !strings.HasPrefix(key, prefix) {
				return "", errRecovery
			}
			key = "otto_folder_shortcuts:" + targetAPI + ":" + strings.TrimPrefix(key, prefix)
		}
		for _, field := range []string{record.Storage, key, record.Value} {
			fmt.Fprintf(&framed, "%d:%s", len([]byte(field)), field)
		}
	}
	scalar := digest([]byte(framed.String()))
	return digest([]byte("otto-continuity-plan-v2\x00" + scalar + selected.SnapshotSHA256 + generation)), nil
}

// ValidateContinuitySelection prevents persisted or callback metadata from
// substituting an IDB snapshot while keeping the old scalar-only plan digest.
func ValidateContinuitySelection(s HostSelection) error {
	version, selected, err := envelopeIndexedDB([]byte(s.EnvelopeJSON), s.Generation)
	if err != nil || s.ContinuityVersion != version {
		return errRecovery
	}
	if selected == nil {
		if s.IndexedDBSHA256 != "" {
			return errRecovery
		}
		return nil
	}
	if s.IndexedDBSHA256 != selected.SnapshotSHA256 {
		return errRecovery
	}
	plan, err := indexedDBPlanDigest([]byte(s.EnvelopeJSON), s.Generation, s.SourceAPIOrigin, s.TargetAPIOrigin, selected)
	if err != nil || plan != s.TypedPlanSHA256 {
		return errRecovery
	}
	return nil
}

// TargetContinuityReceiptDigest uses the same ASCII field order as preApp.
// Version 1 remains the original scalar JSON; version 2 binds the IDB payload.
func TargetContinuityReceiptDigest(s HostSelection, store string) string {
	if s.ContinuityVersion == 2 {
		raw, _ := json.Marshal(struct {
			Version    int    `json:"version"`
			Generation string `json:"generation"`
			Envelope   string `json:"envelope_sha256"`
			Plan       string `json:"typed_plan_sha256"`
			Store      string `json:"target_store_id"`
			IndexedDB  string `json:"indexed_db_sha256"`
		}{2, s.Generation, s.EnvelopeSHA256, s.TypedPlanSHA256, store, s.IndexedDBSHA256})
		return digest(raw)
	}
	raw, _ := json.Marshal(struct {
		Version    int    `json:"version"`
		Generation string `json:"generation"`
		Envelope   string `json:"envelope_sha256"`
		Plan       string `json:"typed_plan_sha256"`
		Store      string `json:"target_store_id"`
	}{1, s.Generation, s.EnvelopeSHA256, s.TypedPlanSHA256, store})
	return digest(raw)
}
