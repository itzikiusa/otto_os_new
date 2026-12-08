package improve

import (
	"context"
	"otto/internal/events"
	"otto/internal/state"
	"testing"
)

func TestImproveHostCreatesActualTypedRunAndChecksAuthorityIdentity(t *testing.T) {
	t.Parallel()
	e, f := manualEngine(t)
	ctx := context.Background()
	foreign, err := events.NewBus(1)
	if err != nil {
		t.Fatal(err)
	}
	defer foreign.Close()
	if !e.UsesStore(f.s) || e.UsesStore(&state.Store{Reader: f.s.Reader, Writer: f.s.Writer}) || e.UsesStore(nil) || !e.UsesEvents(f.bus) || e.UsesEvents(foreign) || e.UsesEvents(nil) {
		t.Fatal("foreign/nil authority accepted")
	}
	var absent *Engine
	if absent.UsesStore(f.s) || absent.UsesEvents(f.bus) || (&Engine{}).UsesStore(f.s) {
		t.Fatal("nil/unconstructed engine accepted")
	}
	row, err := e.CreateRun(ctx, f.ws, TriggerManual)
	if err != nil || row.Trigger != TriggerManual || row.Status != RunRunning || row.ID == "" {
		t.Fatal(row, err)
	}
	actual, err := e.repo.getRun(ctx, row.ID)
	if err != nil || actual.ID != row.ID || actual.WorkspaceID != f.ws {
		t.Fatal(actual, err)
	}
	if _, err := e.CreateRun(ctx, f.ws, TriggerScheduled); err == nil {
		t.Fatal("admission bypassed")
	}
	if err = e.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = e.CreateRun(ctx, f.ws, TriggerManual); err == nil {
		t.Fatal("closed admission")
	}
}
