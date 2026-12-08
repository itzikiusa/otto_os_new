package workflows

import (
	"context"
	"encoding/json"
	"otto/internal/usage/budget"
	"otto/internal/usage/reportmodel"
	"sync/atomic"
	"testing"
)

type panicBudgetTotals struct {
	fixtureSpend
	calls atomic.Int32
}

func (f *panicBudgetTotals) SessionTotalsForBudget(context.Context, uint32, bool) ([]reportmodel.SessionTotals, error) {
	f.calls.Add(1)
	panic("controlled genuine budget-check panic")
}

// Intercept only an escaping test invocation; production uses the same driver
// boundary inside its already-owned goroutine. The RED cannot crash go test.
func controlledRegisteredDriver(s *Service, ctx context.Context, id string, cancel context.CancelFunc) (escaped any) {
	defer func() { escaped = recover() }()
	s.runRegisteredDriver(ctx, id, cancel, nil)
	return nil
}
func TestResidualOrphanDriverBudgetPanicDropsGuardSweepRepairsAndFutureWorkLives(t *testing.T) {
	t.Parallel()
	s, store, _, _ := orphanFixture(t, nil)
	ctx := context.Background()
	totals := &panicBudgetTotals{}
	checker, e := budget.New(store.db, totals)
	if e != nil {
		t.Fatal(e)
	}
	if e = checker.SaveConfig(ctx, budget.Config{Enforce: true, BlockOnExceed: true, Workspaces: []budget.WorkspaceBudget{{WorkspaceID: "w", MonthlyUSD: 10}}}); e != nil {
		t.Fatal(e)
	}
	s.o.Budget = checker
	wf, e := store.Create(ctx, "w", "Panic driver", "", "", Graph{Nodes: []Node{{ID: "gate", Kind: "budget_gate", Params: json.RawMessage(`{"provider":"claude"}`)}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	run := orphanRun(t, store, wf)
	driverCtx, cancel := context.WithCancel(s.ctx)
	s.mu.Lock()
	s.owned[run.ID] = true
	s.active[run.ID] = cancel
	s.permits[run.ID] = true
	s.activeCount++
	s.skips[run.ID] = "fixture-skip"
	s.mu.Unlock()
	if escaped := controlledRegisteredDriver(s, driverCtx, run.ID, cancel); escaped != nil {
		t.Errorf("source Tokio task boundary must contain genuine checker panic, escaped: %v", escaped)
	}
	if totals.calls.Load() != 1 {
		t.Fatal("genuine budget-check panic was not reached", totals.calls.Load())
	}
	if driverCtx.Err() != context.Canceled {
		t.Fatal("original driver cancellation defer lost")
	}
	counts := s.RuntimeCounts()
	s.mu.Lock()
	_, owned := s.owned[run.ID]
	_, skip := s.skips[run.ID]
	s.mu.Unlock()
	if counts.Active != 0 || counts.Drivers != 0 || owned || skip {
		t.Fatal("original driver guard cleanup lost", counts, owned, skip)
	}
	row, e := store.GetRun(ctx, run.ID)
	if e != nil || row.Status != RunRunning || s.OrphanedRunsSwept() != 0 {
		t.Fatal("panic fabricated terminal outcome or count", row, e, s.OrphanedRunsSwept())
	}
	first := s.SweepOrphanedRuns(ctx, nil)
	if _, ok := first[run.ID]; !ok {
		t.Fatal("lost driver not a first-pass suspect")
	}
	s.SweepOrphanedRuns(ctx, first)
	row, e = store.GetRun(ctx, run.ID)
	if e != nil || row.Status != RunError || s.OrphanedRunsSwept() != 1 {
		t.Fatal("actual runtime sweep did not repair lost driver", row, e, s.OrphanedRunsSwept())
	}
	good, e := store.Create(ctx, "w", "Future healthy work", "", "", Graph{Nodes: []Node{{ID: "log", Kind: "log", Params: json.RawMessage(`{"message":"service survived"}`)}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	future, e := s.Start(ctx, StartRequest{WorkflowID: good.ID, WorkspaceID: "w", Input: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	settled := awaitWorkflow(t, store, future.ID)
	if settled.Status != RunSuccess {
		t.Fatal("future actual service work died", settled)
	}
	awaitOwnedExit(t, s, future.ID)
}
