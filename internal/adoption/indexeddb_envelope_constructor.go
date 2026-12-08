package adoption

import "encoding/json"

// IndexedDBEnvelopeArtifact is exact archive wire plus its versioned digests.
// It is not proof that WebKit ran and grants no source-path/native authority.
// The desktop native exporter supplies the normalized typed snapshot; the
// selected document independently validates the shared codec before any write.
type IndexedDBEnvelopeArtifact struct {
	EnvelopeJSON                                     []byte
	EnvelopeSHA256, TypedPlanSHA256, IndexedDBSHA256 string
}

// NewIndexedDBEnvelope binds an explicit scalar generation to an exact native
// codec snapshot. It never reads stores, activates a profile or rewrites an
// existing V2 selection. Native numeric UTF-16 wire is preserved byte-for-byte.
func NewIndexedDBEnvelope(scalar []byte, generation, sourceAPIOrigin, targetAPIOrigin, snapshotJSON string) (IndexedDBEnvelopeArtifact, error) {
	var empty IndexedDBEnvelopeArtifact
	if !digestPattern.MatchString(generation) || snapshotJSON == "" {
		return empty, errRecovery
	}
	for i := 0; i < len(snapshotJSON); i++ {
		if snapshotJSON[i] >= 128 {
			return empty, errRecovery
		}
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(scalar, &fields) != nil || fields == nil {
		return empty, errRecovery
	}
	if _, exists := fields["indexed_db"]; exists {
		return empty, errRecovery
	}
	if raw, exists := fields["version"]; exists {
		var version int
		if json.Unmarshal(raw, &version) != nil || version != 1 {
			return empty, errRecovery
		}
	}
	var copiedGeneration string
	if json.Unmarshal(fields["generation"], &copiedGeneration) != nil || copiedGeneration != generation {
		return empty, errRecovery
	}
	var records []json.RawMessage
	if json.Unmarshal(fields["records"], &records) != nil || records == nil {
		return empty, errRecovery
	}
	selected := IndexedDBBinding{SourceGeneration: generation, SnapshotJSON: snapshotJSON, SnapshotSHA256: digest([]byte("otto-continuity-indexeddb-v1\x00" + snapshotJSON))}
	raw, e := json.Marshal(selected)
	if e != nil {
		return empty, e
	}
	fields["version"] = json.RawMessage("2")
	fields["indexed_db"] = raw
	envelope, e := json.Marshal(fields)
	if e != nil {
		return empty, e
	}
	// Reuse actual normal archive validation. This intentionally does not claim
	// to replace the shared product codec's detailed schema/type validation.
	version, bound, e := envelopeIndexedDB(envelope, generation)
	if e != nil || version != 2 || bound == nil {
		return empty, errRecovery
	}
	plan, e := indexedDBPlanDigest(envelope, generation, sourceAPIOrigin, targetAPIOrigin, bound)
	if e != nil {
		return empty, e
	}
	return IndexedDBEnvelopeArtifact{EnvelopeJSON: envelope, EnvelopeSHA256: digest(envelope), TypedPlanSHA256: plan, IndexedDBSHA256: bound.SnapshotSHA256}, nil
}
