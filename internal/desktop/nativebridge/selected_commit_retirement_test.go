package nativebridge

import (
	"context"
	"testing"

	"otto/internal/desktop/bridge"
)

// This explicit private journal boundary fixture retires the actual transport
// caller after final admission, inside the pure journal operation. It models
// ordering, not physical disk durability or actual native readiness.
type retiringSelectedJournal struct {
	*continuityJournalFixture
	retire func() error
}

func (j retiringSelectedJournal) Commit(ctx context.Context, generation, envelope, plan, readback string) error {
	if err := j.retire(); err != nil {
		return err
	}
	return j.continuityJournalFixture.Commit(ctx, generation, envelope, plan, readback)
}

func TestSelectedCommitAdmittedBeforeRetirementKeepsDurableCompletionButBlocksOldResponse(t *testing.T) {
	h, c, registry, journal, _, frame, selection := continuityFixture(t, "pending")
	if err := registry.Replace(selection.Registry); err != nil {
		t.Fatal(err)
	}
	lease := continuityObject(t, continuityCall(h, frame, "continuity_begin", nil))["lease"].(string)
	_ = continuityObject(t, continuityCall(h, frame, "continuity_data_ready", continuityReadyArgs(selection, lease)))
	c.journal = retiringSelectedJournal{continuityJournalFixture: journal, retire: func() error {
		_, err := h.documentReady(frame)
		return err
	}}
	response := continuityCall(h, frame, "continuity_commit", map[string]any{"lease": lease, "readback_digest": selection.TypedPlanSHA256})
	if response.Error == nil {
		t.Fatal("retired document received successful commit/App release")
	}
	if journal.state != "committed" {
		t.Fatal("admitted final journal operation lost completed phase", journal.state)
	}
	if c.state != "blocked" {
		t.Fatal("retired writer's coordinator did not remain blocked", c.state)
	}
	priorEvents := append([]string(nil), journal.events...)
	// A new host/coordinator must consult current readiness, using its current
	// endpoint; historical completion supplies no new native admission itself.
	restart, err := newContinuityCoordinator(selection, journal)
	if err != nil {
		t.Fatal(err)
	}
	readyCalls := 0
	if err = restart.BindNormalOwner(&selectedNormalFixture{assert: func(context.Context, bridge.Caller) error { readyCalls++; return nil }}); err != nil {
		t.Fatal(err)
	}
	restartedHost := newHost(bridge.Services{Continuity: restart, Windows: bridge.NewWindowRegistry()}, nil)
	restartedHost.apiOrigin = "http://127.0.0.1:18888"
	if err = restartedHost.BindContinuityStore(&continuityStoreFixture{valid: true, uid: selection.OwnerUID}); err != nil {
		t.Fatal(err)
	}
	target, err := restartedHost.register(930, "main", selection.TargetOrigin)
	if err != nil {
		t.Fatal(err)
	}
	fresh := NativeMessage{ViewID: target.ViewID, Generation: target.Generation, MainFrame: true, URL: selection.TargetOrigin + "/index.html", Origin: selection.TargetOrigin}
	status := continuityObject(t, continuityCall(restartedHost, fresh, "continuity_status", nil))
	if status["state"] != "committed" || readyCalls != 1 {
		t.Fatal("restart bypassed current readiness", status["state"], readyCalls)
	}
	if continuityCall(restartedHost, fresh, "continuity_begin", nil).Error == nil {
		t.Fatal("completed restart replayed import")
	}
	if len(journal.events) != len(priorEvents) {
		t.Fatal("restart added import/journal operations")
	}
	for i := range priorEvents {
		if journal.events[i] != priorEvents[i] {
			t.Fatal("restart replaced completed journal history")
		}
	}
}
