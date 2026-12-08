package nativebridge

import (
	"context"
	"errors"
	"otto/internal/desktop/bridge"
	"testing"
)

type selectedNormalFixture struct {
	activate, assert func(context.Context, bridge.Caller) error
}

func (o *selectedNormalFixture) ActivateNormal(ctx context.Context, c bridge.Caller) error {
	if o.activate != nil {
		return o.activate(ctx, c)
	}
	return nil
}
func (o *selectedNormalFixture) AssertNormalReady(ctx context.Context, c bridge.Caller) error {
	if o.assert != nil {
		return o.assert(ctx, c)
	}
	return nil
}
func TestSelectedNormalOwnerBindsOnceBeforeNativeHost(t *testing.T) {
	_, _, _, journal, _, _, selection := continuityFixture(t, "pending")
	coordinator, err := newContinuityCoordinator(selection, journal)
	if err != nil {
		t.Fatal(err)
	}
	owner := &selectedNormalFixture{}
	if err := coordinator.BindNormalOwner(owner); err != nil {
		t.Fatal(err)
	}
	if err := coordinator.BindNormalOwner(owner); err == nil {
		t.Fatal("normal readiness owner replaced")
	}
	h, c, _, _, _, _, _ := continuityFixture(t, "pending")
	_ = h
	if err := c.BindNormalOwner(owner); err == nil {
		t.Fatal("late owner replaced captured native composition")
	}
}
func TestSelectedNormalOwnerCommittedRefusalCannotReleaseAppOrReplay(t *testing.T) {
	h, c, _, journal, _, frame, _ := continuityFixture(t, "committed")
	refused := errors.New("synthetic current boot not admitted")
	calls := 0
	c.normal = &selectedNormalFixture{assert: func(_ context.Context, caller bridge.Caller) error {
		calls++
		if !h.transport.OwnsCaller(caller) {
			t.Fatal("caller identity detached")
		}
		return refused
	}}
	result := continuityObject(t, continuityCall(h, frame, "continuity_status", nil))
	if result["state"] != "blocked" || calls != 1 {
		t.Fatal(result, calls)
	}
	if len(journal.events) != 0 {
		t.Fatal("current admission replayed archive", journal.events)
	}
}
func TestSelectedNormalOwnerActivationBeforeJournalAndAfterDataReady(t *testing.T) {
	h, c, registry, journal, _, frame, selection := continuityFixture(t, "pending")
	_ = registry.Replace(selection.Registry)
	calls := 0
	c.normal = &selectedNormalFixture{activate: func(_ context.Context, caller bridge.Caller) error {
		calls++
		if journal.state != "data_ready" || !h.transport.OwnsCaller(caller) {
			t.Fatal("activation before actual DataReady or detached caller")
		}
		journal.events = append(journal.events, "actual_activation")
		return nil
	}}
	begun := continuityObject(t, continuityCall(h, frame, "continuity_begin", nil))
	lease := begun["lease"].(string)
	if continuityCall(h, frame, "continuity_commit", map[string]any{"lease": lease, "readback_digest": selection.TypedPlanSHA256}).Error == nil || calls != 0 {
		t.Fatal("premature activation")
	}
	_ = continuityObject(t, continuityCall(h, frame, "continuity_data_ready", continuityReadyArgs(selection, lease)))
	_ = continuityObject(t, continuityCall(h, frame, "continuity_commit", map[string]any{"lease": lease, "readback_digest": selection.TypedPlanSHA256}))
	if calls != 1 || len(journal.events) < 2 || journal.events[len(journal.events)-2] != "actual_activation" || journal.events[len(journal.events)-1] != "commit" {
		t.Fatal(journal.events, calls)
	}
}
func TestSelectedNormalOwnerRetiredCallerCannotReachDurableCommit(t *testing.T) {
	h, c, registry, journal, _, frame, selection := continuityFixture(t, "pending")
	_ = registry.Replace(selection.Registry)
	c.normal = &selectedNormalFixture{activate: func(context.Context, bridge.Caller) error { _, err := h.documentReady(frame); return err }}
	lease := continuityObject(t, continuityCall(h, frame, "continuity_begin", nil))["lease"].(string)
	_ = continuityObject(t, continuityCall(h, frame, "continuity_data_ready", continuityReadyArgs(selection, lease)))
	if continuityCall(h, frame, "continuity_commit", map[string]any{"lease": lease, "readback_digest": selection.TypedPlanSHA256}).Error == nil {
		t.Fatal("retired caller committed")
	}
	for _, event := range journal.events {
		if event == "commit" {
			t.Fatal("journal committed after document replacement")
		}
	}
	if journal.state != "data_ready" {
		t.Fatal("DataReady lost", journal.state)
	}
}
