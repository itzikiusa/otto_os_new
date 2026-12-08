package nativebridge

import (
	"testing"
)

func TestContinuityCoordinatorRevokedAfterDataReadyBlocksSameProcessReuse(t *testing.T) {
	h, c, registry, journal, _, f, s := continuityFixture(t, "pending")
	_ = registry.Replace(s.Registry)

	lease := continuityObject(t, continuityCall(h, f, "continuity_begin", nil))["lease"].(string)
	ready := continuityObject(t, continuityCall(h, f, "continuity_data_ready", continuityReadyArgs(s, lease)))
	if ready["state"] != "data_ready" {
		t.Fatalf("expected data_ready, got %v", ready)
	}

	c.mu.Lock()
	writer := c.writer
	c.mu.Unlock()
	c.revoked(writer)

	if st := continuityObject(t, continuityCall(h, f, "continuity_status", nil)); st["state"] != "blocked" {
		t.Fatalf("expected blocked status after revoked(), got %v", st)
	}
	if continuityCall(h, f, "continuity_begin", nil).Error == nil {
		t.Fatal("same-process continuity_begin must fail after revoked()")
	}
	if continuityCall(h, f, "continuity_assert", map[string]any{"lease": lease}).Error == nil {
		t.Fatal("stale lease continuity_assert must fail after revoked()")
	}
	if continuityCall(h, f, "continuity_commit", map[string]any{"lease": lease, "readback_digest": s.TypedPlanSHA256}).Error == nil {
		t.Fatal("stale lease continuity_commit must fail after revoked()")
	}
	if continuityCall(h, f, "continuity_abort", map[string]any{"lease": lease, "rollback_complete": true}).Error == nil {
		t.Fatal("post-DataReady continuity_abort must fail after revoked()")
	}
	if journal.state != "data_ready" {
		t.Fatalf("durable journal state must remain data_ready for next-launch resume, got %q", journal.state)
	}
}

func TestContinuityCoordinatorClosedAfterDataReadyBlocksSameProcessReuse(t *testing.T) {
	h, c, registry, journal, _, f, s := continuityFixture(t, "pending")
	_ = registry.Replace(s.Registry)

	lease := continuityObject(t, continuityCall(h, f, "continuity_begin", nil))["lease"].(string)
	ready := continuityObject(t, continuityCall(h, f, "continuity_data_ready", continuityReadyArgs(s, lease)))
	if ready["state"] != "data_ready" {
		t.Fatalf("expected data_ready, got %v", ready)
	}

	c.closed()

	if st := continuityObject(t, continuityCall(h, f, "continuity_status", nil)); st["state"] != "blocked" {
		t.Fatalf("expected blocked status after closed(), got %v", st)
	}
	if continuityCall(h, f, "continuity_begin", nil).Error == nil {
		t.Fatal("same-process continuity_begin must fail after closed()")
	}
	if continuityCall(h, f, "continuity_commit", map[string]any{"lease": lease, "readback_digest": s.TypedPlanSHA256}).Error == nil {
		t.Fatal("stale lease continuity_commit must fail after closed()")
	}
	if journal.state != "data_ready" {
		t.Fatalf("durable journal state must remain data_ready for next-launch resume, got %q", journal.state)
	}
}
