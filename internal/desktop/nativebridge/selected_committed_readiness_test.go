package nativebridge

import "testing"

// A durable migration receipt is historical state, not admission of this boot's
// HTTP/IPC listeners and authenticated native peer. No readiness owner is bound
// by this existing fixture.
func TestSelectedCommittedAppRequiresCurrentBootReadiness(t *testing.T) {
	h, coordinator, _, journal, _, frame, _ := continuityFixture(t, "committed")
	coordinator.normal = nil // Explicitly absent current boot capability; fixture now binds one for existing positive controls.
	h.apiOrigin = "http://127.0.0.1:18888"
	result := continuityObject(t, continuityCall(h, frame, "continuity_status", nil))
	if result["state"] != "blocked" {
		t.Fatalf("historical journal released App without current native admission: %v", result)
	}
	if len(journal.events) != 0 {
		t.Fatal("readiness failure replayed old import", journal.events)
	}
}
