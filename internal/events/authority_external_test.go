package events_test

import (
	"context"
	"path/filepath"
	"testing"

	"otto/internal/events"
	"otto/internal/proof"
	"otto/internal/state"
)

// Relocated from proof.TestProofUsesEventsRequiresActualSelectedAuthority:
// preserve its actual selected-authority acceptance and same-ring facade
// rejection, without copying a Mutex/Once or weakening to an unrelated ring.
func TestProofUsesEventsRejectsSharedRingFacade(t *testing.T) {
	store, err := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	bus, clone, err := events.NewSharedRingBusTestPair(64)
	if err != nil {
		t.Fatal(err)
	}
	defer bus.Close()
	service, err := proof.New(proof.Options{Store: store, Events: bus})
	if err != nil {
		t.Fatal(err)
	}
	if !service.UsesEvents(bus) {
		t.Fatal("actual bus identity was not preserved")
	}
	if service.UsesEvents(clone) {
		t.Fatal("copied bus facade accepted")
	}
}
