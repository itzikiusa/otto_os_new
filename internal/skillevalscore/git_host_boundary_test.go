package skillevalscore

import (
	"context"
	"otto/internal/events"
	"otto/internal/proof"
	"otto/internal/skillrepo"
	"otto/internal/state"
	"path/filepath"
	"testing"
)

func TestSkillEvalScoreNeutralGitHostWithoutGitService(t *testing.T) {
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
	svc, err := New(Options{
		Store:   db,
		Evals:   skillrepo.NewEvals(db),
		Proof:   p,
		GitHost: NewNeutralGitHost(db),
		Events:  bus,
	})
	if err != nil || !svc.UsesStore(db) || !svc.UsesEvents(bus) {
		t.Fatalf("New with neutral GitHost failed: svc=%v err=%v", svc, err)
	}
}
