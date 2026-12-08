package proof

import (
	"otto/internal/events"
	"otto/internal/state"
	"testing"
)

func TestProofUsesEventsRequiresActualSelectedAuthority(t *testing.T) {
	service, _, bus := proofFixture(t)
	other, err := events.NewBus(8)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	var absent *Service
	for name, candidate := range map[string]*Service{"nil": absent, "zero": {}, "bus-only": {events: bus}, "empty-store": {repo: NewRepository(&state.Store{}), events: bus}} {
		if candidate.UsesEvents(bus) {
			t.Fatalf("%s accepted uninitialized authority", name)
		}
	}
	if !service.UsesEvents(bus) || service.UsesEvents(nil) || service.UsesEvents(other) {
		t.Fatal("actual bus identity was not preserved")
	}
}
