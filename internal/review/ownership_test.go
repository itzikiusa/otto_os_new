package review

import (
	"context"
	"otto/internal/events"
	"otto/internal/state"
	"path/filepath"
	"testing"
)

func TestReviewOwnershipAccessorsUseCapturedIdentity(t *testing.T) {
	s, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "owned.sqlite"))
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	other, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "foreign.sqlite"))
	if e != nil {
		t.Fatal(e)
	}
	defer other.Close()
	bus, e := events.NewBus(1)
	if e != nil {
		t.Fatal(e)
	}
	defer bus.Close()
	foreign, e := events.NewBus(1)
	if e != nil {
		t.Fatal(e)
	}
	defer foreign.Close()
	repo := NewRepository(s)
	r := &Runtime{o: RuntimeOptions{Reviews: repo, Events: bus}}
	if r.Repository() != repo || !r.UsesStore(s) || r.UsesStore(other) || r.UsesStore(nil) || !repo.UsesStore(s) || repo.UsesStore(other) || !r.UsesEvents(bus) || r.UsesEvents(foreign) || r.UsesEvents(nil) {
		t.Fatal("captured identity mismatch")
	}
	var nilRuntime *Runtime
	var nilRepo *Repository
	if nilRuntime.Repository() != nil || nilRuntime.UsesStore(s) || nilRuntime.UsesEvents(bus) || nilRepo.UsesStore(s) || (&Runtime{}).UsesStore(s) || (&Repository{}).UsesStore(s) || NewRepository(&state.Store{}).UsesStore(&state.Store{}) {
		t.Fatal("nil/uninitialized accepted")
	}
	copied := *repo
	if !copied.UsesStore(s) {
		t.Fatal("copy changed captured store identity")
	}
}
