package activityruntime

import (
	"context"
	"otto/internal/events"
	"otto/internal/proof"
	"otto/internal/state"
	"path/filepath"
	"testing"
)

func TestProofGateNeutralGitHostWithoutGitService(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db, err := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	bus, err := events.NewBus(16)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(bus.Close)
	p, err := proof.New(proof.Options{Store: db, Events: bus})
	if err != nil {
		t.Fatal(err)
	}
	gate, err := NewProofGate(ProofGateOptions{
		Lifecycle:   ctx,
		Store:       db,
		Proof:       p,
		GitHost:     NewNeutralProofGateGitHost(db),
		Events:      bus,
		Environment: []string{},
	})
	if err != nil {
		t.Fatalf("NewProofGate neutral host failed: %v", err)
	}
	if err := gate.Close(ctx); err != nil {
		t.Fatal(err)
	}
}
