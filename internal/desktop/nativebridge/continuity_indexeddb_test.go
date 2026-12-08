package nativebridge

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"
)

func TestIndexedDBCoordinatorStatusAndReceiptBindExactSelection(t *testing.T) {
	_, _, _, journal, _, _, selected := continuityFixture(t, "pending")
	hash := func(s string) string { sum := sha256.Sum256([]byte(s)); return hex.EncodeToString(sum[:]) }
	snapshot := `{"version":1,"editor":null,"clip":null}`
	selected.ContinuityVersion = 2
	selected.IndexedDBSHA256 = hash("otto-continuity-indexeddb-v1\x00" + snapshot)
	raw, err := json.Marshal(map[string]any{"version": 2, "generation": selected.Generation, "records": []any{}, "indexed_db": map[string]any{"source_generation": selected.Generation, "snapshot_json": snapshot, "snapshot_sha256": selected.IndexedDBSHA256}})
	if err != nil {
		t.Fatal(err)
	}
	selected.EnvelopeJSON = string(raw)
	selected.EnvelopeSHA256 = hash(string(raw))
	selected.TypedPlanSHA256 = hash("otto-continuity-plan-v2\x00" + hash("otto-continuity-records-v1\x00") + selected.IndexedDBSHA256 + selected.Generation)
	c, err := newContinuityCoordinator(selected, journal)
	if err != nil {
		t.Fatal(err)
	}
	status := c.statusLocked()
	if status["continuity_version"] != 2 || status["indexed_db_sha256"] != selected.IndexedDBSHA256 || status["typed_plan_sha256"] != selected.TypedPlanSHA256 {
		t.Fatal("coordinator omitted selected IDB identity")
	}
	bad := selected
	bad.IndexedDBSHA256 = hash("different")
	if _, err = newContinuityCoordinator(bad, journal); err == nil {
		t.Fatal("coordinator accepted changed IDB digest")
	}
	bad = selected
	bad.ContinuityVersion = 0
	if _, err = newContinuityCoordinator(bad, journal); err == nil {
		t.Fatal("coordinator accepted scalar downgrade")
	}
}
