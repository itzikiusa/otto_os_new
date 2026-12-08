package workflows

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"otto/internal/events"
	"otto/internal/meta"
	"otto/internal/providerresolve"
	"otto/internal/settings"
	"otto/internal/usage/budget"
	"otto/internal/usage/reportmodel"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fixtureBudgetRows struct {
	rows []reportmodel.SessionTotals
	err  error
}

func (f fixtureBudgetRows) SessionTotals(context.Context, uint32, bool) ([]reportmodel.SessionTotals, error) {
	return f.rows, f.err
}
func (f fixtureBudgetRows) SessionTotalsForBudget(context.Context, uint32, bool) ([]reportmodel.SessionTotals, error) {
	return f.rows, f.err
}
func (f fixtureBudgetRows) SessionTotalsBackground(context.Context, uint32, bool) ([]reportmodel.SessionTotals, bool) {
	return f.rows, f.err == nil
}
func clockService(t *testing.T, clock Clock, max int, rows fixtureBudgetRows) (*Service, *Store) {
	t.Helper()
	store, db := workflowDB(t)
	bus, e := events.NewBus(128)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	budgets, e := budget.New(db, rows)
	if e != nil {
		t.Fatal(e)
	}
	registry := meta.NewRegistry(nil, meta.Host{LookupEnv: func(string) (string, bool) { return "", false }, ResolvesOnPath: func(string) bool { return false }})
	providers, e := providerresolve.New(db, registry)
	if e != nil {
		t.Fatal(e)
	}
	s, e := NewService(unitServiceOptions(ServiceOptions{Store: store, Triggers: NewTriggersStore(db), Progress: NewProgressStore(db), Workspaces: workspaces.New(db), Budget: budgets, Providers: providers, Events: bus, DataDir: t.TempDir(), Lifecycle: context.Background(), MaxParallelRuns: max, Clock: clock}))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(s.Close)
	return s, store
}
func waitingGateReady(t *testing.T, s *Service, store *Store, id string) WorkflowRun {
	t.Helper()
	r := awaitApproval(t, store, id)
	eventually(t, func() bool {
		s.mu.Lock()
		b := s.budgets[id]
		parked := s.parked[id]
		s.mu.Unlock()
		if b == nil {
			return false
		}
		b.mu.Lock()
		paused := b.paused
		b.mu.Unlock()
		return parked && paused
	})
	return r
}
func decide(t *testing.T, s *Service, store *Store, id string, approved bool) {
	t.Helper()
	r, e := store.GetRun(context.Background(), id)
	if e != nil || r.ApprovalNodeID == nil {
		t.Fatal(r, e)
	}
	var actor *string
	if approved {
		actor = ptrString("u")
	}
	rev, e := store.RecordApproval(context.Background(), id, *r.ApprovalNodeID, actor, "reviewed", nil)
	if e != nil {
		t.Fatal(e)
	}
	_, _ = s.o.Events.Publish(events.WorkflowRunUpdated{WorkspaceID: r.WorkspaceID, RunID: id, Status: "running", NodeID: r.ApprovalNodeID, Rev: rev})
}
func delayGraph() Graph {
	return Graph{Nodes: []Node{{ID: "delay", Kind: "delay", Params: json.RawMessage(`{"ms":10000}`)}}}
}
func approvalGraph() Graph {
	return Graph{Nodes: []Node{{ID: "gate", Kind: "human_approval"}, {ID: "after", Kind: "log"}}, Edges: []Edge{{ID: "next", Source: "gate", Target: "after"}}}
}
func TestApprovalReleasesSlotAndFIFOReacquiresAfterQueuedRun(t *testing.T) {
	t.Parallel()
	clock := newFakeClock()
	s, store := clockService(t, clock, 1, fixtureBudgetRows{})
	gate := startGraph(t, s, store, approvalGraph())
	waitingGateReady(t, s, store, gate.ID)
	b := startGraph(t, s, store, delayGraph())
	eventually(t, func() bool { return s.RuntimeCounts().Active == 1 && clock.hasTimer(10*time.Second) })
	c := startGraph(t, s, store, delayGraph())
	decide(t, s, store, gate.ID, true)
	eventually(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.queue) == 2 && s.queue[0] == c.ID && s.queue[1] == gate.ID
	})
	counts := s.RuntimeCounts()
	if counts.Active != 1 || counts.Parked != 1 || counts.Drivers != 2 {
		t.Fatal(counts)
	}
	clock.advance(10 * time.Second)
	_ = awaitWorkflow(t, store, b.ID)
	eventually(t, func() bool {
		r, _ := store.GetRun(context.Background(), c.ID)
		return r.Status == RunRunning && clock.hasTimer(10*time.Second)
	})
	r, _ := store.GetRun(context.Background(), gate.ID)
	if r.Status != RunRunning {
		t.Fatal("approval overtook queued run", r)
	}
	clock.advance(10 * time.Second)
	_ = awaitWorkflow(t, store, c.ID)
	got := awaitWorkflow(t, store, gate.ID)
	awaitOwnedExit(t, s, gate.ID)
	if got.Status != RunSuccess {
		t.Fatal(got)
	}
	eventually(t, func() bool { return s.RuntimeCounts() == (RuntimeCounts{}) })
}
func TestCanceledApprovalReacquireWaiterRemovedAndCloseJoins(t *testing.T) {
	t.Parallel()
	clock := newFakeClock()
	s, store := clockService(t, clock, 1, fixtureBudgetRows{})
	gate := startGraph(t, s, store, approvalGraph())
	waitingGateReady(t, s, store, gate.ID)
	_ = startGraph(t, s, store, delayGraph())
	eventually(t, func() bool { return clock.hasTimer(10 * time.Second) })
	decide(t, s, store, gate.ID, true)
	eventually(t, func() bool { return s.RuntimeCounts().Queued == 1 })
	if _, e := store.RequestCancel(context.Background(), gate.ID); e != nil {
		t.Fatal(e)
	}
	awaitOwnedExit(t, s, gate.ID)
	eventually(t, func() bool { return s.RuntimeCounts().Queued == 0 })
	got, _ := store.GetRun(context.Background(), gate.ID)
	if got.Status != RunCanceled {
		t.Fatal(got)
	}
	s.Close()
	if counts := s.RuntimeCounts(); counts != (RuntimeCounts{}) {
		t.Fatal(counts)
	}
}
func TestQueuedRowsHaveNoDriversAndActiveBound(t *testing.T) {
	t.Parallel()
	clock := newFakeClock()
	s, store := clockService(t, clock, 2, fixtureBudgetRows{})
	for i := 0; i < 12; i++ {
		_ = startGraph(t, s, store, delayGraph())
	}
	eventually(t, func() bool { c := s.RuntimeCounts(); return c.Active == 2 && c.Drivers == 2 && c.Queued == 10 })
	s.Close()
	if c := s.RuntimeCounts(); c != (RuntimeCounts{}) {
		t.Fatal(c)
	}
}
func TestApprovalTimeoutDefaultMinimumAndSafetyRead(t *testing.T) {
	t.Parallel()
	for _, timeout := range []string{`"wrong"`, `0`} {
		t.Run(timeout, func(t *testing.T) {
			clock := newFakeClock()
			s, store := clockService(t, clock, 1, fixtureBudgetRows{})
			g := approvalGraph()
			g.Nodes[0].Params = json.RawMessage(`{"timeout_s":` + timeout + `}`)
			r := startGraph(t, s, store, g)
			waitingGateReady(t, s, store, r.ID)
			eventually(t, func() bool { return clock.hasTimer(approvalSafetyRecheck) })
			advance := 59 * time.Second
			if timeout == `"wrong"` {
				advance = 23 * time.Hour
			}
			clock.advance(advance)
			time.Sleep(time.Millisecond)
			got, _ := store.GetRun(context.Background(), r.ID)
			if got.Status != RunRunning {
				t.Fatal("deadline too early", got)
			}
			eventually(t, func() bool { return clock.hasTimer(approvalSafetyRecheck) || clock.hasTimer(time.Second) })
			if timeout == `"wrong"` {
				clock.advance(time.Hour + time.Second)
			} else {
				clock.advance(time.Second)
			}
			got = awaitWorkflow(t, store, r.ID)
			awaitOwnedExit(t, s, r.ID)
			if got.Status != RunError || got.WaitingApproval || got.Nodes[0].Error == nil || !strings.Contains(*got.Nodes[0].Error, "timed out waiting") {
				t.Fatal(got)
			}
		})
	}
	clock := newFakeClock()
	s, store := clockService(t, clock, 1, fixtureBudgetRows{})
	r := startGraph(t, s, store, approvalGraph())
	waitingGateReady(t, s, store, r.ID)
	eventually(t, func() bool { return clock.hasTimer(30 * time.Second) })
	if _, e := store.RecordApproval(context.Background(), r.ID, "gate", ptrString("u"), "no event", nil); e != nil {
		t.Fatal(e)
	}
	clock.advance(30 * time.Second)
	got := awaitWorkflow(t, store, r.ID)
	awaitOwnedExit(t, s, r.ID)
	if got.Status != RunSuccess {
		t.Fatal(got)
	}
}
func TestHumanRejectionCancelPreviewAndLoopContinue(t *testing.T) {
	t.Parallel()
	clock := newFakeClock()
	s, store := clockService(t, clock, 1, fixtureBudgetRows{})
	r := startGraph(t, s, store, approvalGraph())
	waitingGateReady(t, s, store, r.ID)
	decide(t, s, store, r.ID, false)
	got := awaitWorkflow(t, store, r.ID)
	awaitOwnedExit(t, s, r.ID)
	if got.Status != RunError || got.Nodes[0].Error == nil || !strings.Contains(*got.Nodes[0].Error, "rejected — reviewed") {
		t.Fatal(got)
	}
	r = startGraph(t, s, store, approvalGraph())
	waitingGateReady(t, s, store, r.ID)
	if _, e := store.RequestCancel(context.Background(), r.ID); e != nil {
		t.Fatal(e)
	}
	got = awaitWorkflow(t, store, r.ID)
	awaitOwnedExit(t, s, r.ID)
	if got.Status != RunCanceled || strings.Contains(string(got.Nodes[0].Output), `"approved":true`) {
		t.Fatal(got)
	}
	g := Graph{Nodes: []Node{{ID: "loop", Kind: "loop", Params: json.RawMessage(`{"max_iterations":1,"steps":[{"kind":"transform","params":{"json":{"before":true}}},{"kind":"human_approval"},{"kind":"transform","params":{"json":{"after":true}}}]}`)}}}
	r = startGraph(t, s, store, g)
	waitingGateReady(t, s, store, r.ID)
	decide(t, s, store, r.ID, true)
	got = awaitWorkflow(t, store, r.ID)
	awaitOwnedExit(t, s, r.ID)
	cps, e := store.Checkpoints(context.Background(), r.ID)
	if e != nil || got.Status != RunSuccess {
		t.Fatal(got, cps, e)
	}
	for _, cp := range cps {
		if cp.Status != NodeSuccess || cp.Attempts != 1 {
			t.Fatal("loop checkpoint replayed", cp)
		}
	}
	wf, e := store.Create(context.Background(), "w", "Preview", "", "", approvalGraph(), "u")
	if e != nil {
		t.Fatal(e)
	}
	r, e = s.Start(context.Background(), StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", Input: json.RawMessage(`{"publication_preview":null}`)})
	if e != nil {
		t.Fatal(e)
	}
	got = awaitWorkflow(t, store, r.ID)
	awaitOwnedExit(t, s, r.ID)
	if got.Status != RunError || got.WaitingApproval || got.Nodes[0].Error == nil || !strings.Contains(*got.Nodes[0].Error, "preview host unavailable") {
		t.Fatal(got)
	}
}
func TestBudgetUsesActualRulesWarningsBlocksUnavailableAndDefault(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"warn", "block", "unavailable-warn", "unavailable-block"} {
		t.Run(kind, func(t *testing.T) {
			rows := fixtureBudgetRows{rows: []reportmodel.SessionTotals{{WorkspaceID: "w", Provider: "codex", CostUSD: 2}}}
			if strings.HasPrefix(kind, "unavailable") {
				rows.err = errors.New("fixture accounting unavailable")
			}
			s, store := clockService(t, nil, 1, rows)
			b := s.o.Budget.(*budget.Service)
			block := strings.HasSuffix(kind, "block")
			if e := b.SaveConfig(context.Background(), budget.Config{Enforce: true, BlockOnExceed: block, Workspaces: []budget.WorkspaceBudget{{WorkspaceID: "w", MonthlyUSD: 1}}}); e != nil {
				t.Fatal(e)
			}
			g := Graph{Nodes: []Node{{ID: "gate", Kind: "budget_gate", Params: json.RawMessage(`{"provider":"codex"}`)}}}
			r := startGraph(t, s, store, g)
			got := awaitWorkflow(t, store, r.ID)
			awaitOwnedExit(t, s, r.ID)
			if block {
				if got.Status != RunError || got.Nodes[0].Error == nil {
					t.Fatal(got)
				}
			} else {
				if got.Status != RunSuccess {
					t.Fatal(got)
				}
				if strings.HasPrefix(kind, "unavailable") && !strings.Contains(string(got.Nodes[0].Output), "Budget spend unavailable") {
					t.Fatal(got)
				}
				if kind == "warn" && !strings.Contains(string(got.Nodes[0].Output), `"exceeded":true`) {
					t.Fatal(got)
				}
			}
		})
	}
	s, store := clockService(t, nil, 1, fixtureBudgetRows{rows: []reportmodel.SessionTotals{{WorkspaceID: "w", Provider: "codex", CostUSD: 2}}})
	if e := settings.New(store.db).Put(context.Background(), "default_provider", json.RawMessage(`"codex"`)); e != nil {
		t.Fatal(e)
	}
	if e := s.o.Budget.(*budget.Service).SaveConfig(context.Background(), budget.Config{Enforce: true, BlockOnExceed: true, Providers: []budget.ProviderBudget{{Provider: "codex", MonthlyUSD: 1}}}); e != nil {
		t.Fatal(e)
	}
	r := startGraph(t, s, store, Graph{Nodes: []Node{{ID: "gate", Kind: "budget_gate"}}})
	got := awaitWorkflow(t, store, r.ID)
	awaitOwnedExit(t, s, r.ID)
	if got.Status != RunError || got.Nodes[0].Error == nil {
		t.Fatal(got)
	}
}

func TestActualDelayCancelAndBudgetExplicitOverrides(t *testing.T) {
	t.Parallel()
	s, store := clockService(t, nil, 1, fixtureBudgetRows{})
	r := startGraph(t, s, store, delayGraph())
	eventually(t, func() bool {
		got, _ := store.GetRun(context.Background(), r.ID)
		return got.Status == RunRunning && len(got.Nodes) > 0 && got.Nodes[0].Attempts != nil
	})
	start := time.Now()
	if _, e := store.RequestCancel(context.Background(), r.ID); e != nil {
		t.Fatal(e)
	}
	awaitOwnedExit(t, s, r.ID)
	if time.Since(start) > time.Second {
		t.Fatal("delay did not cancel promptly")
	}
	s, store = clockService(t, nil, 1, fixtureBudgetRows{rows: []reportmodel.SessionTotals{{WorkspaceID: "w", Provider: "codex", CostUSD: 2}}})
	if e := s.o.Budget.(*budget.Service).SaveConfig(context.Background(), budget.Config{Enforce: true, BlockOnExceed: true, Workspaces: []budget.WorkspaceBudget{{WorkspaceID: "w", MonthlyUSD: 1}}}); e != nil {
		t.Fatal(e)
	}
	r = startGraph(t, s, store, Graph{Nodes: []Node{{ID: "budget", Kind: "budget_gate", Params: json.RawMessage(`{"provider":"codex","workspace_id":""}`)}}})
	got := awaitWorkflow(t, store, r.ID)
	awaitOwnedExit(t, s, r.ID)
	if got.Status != RunSuccess {
		t.Fatal("empty explicit workspace override must stay empty", got)
	}
	// An explicit provider bypasses the optional resolver and is not trimmed.
	s.o.Providers = nil
	if e := s.o.Budget.(*budget.Service).SaveConfig(context.Background(), budget.Config{Enforce: true, BlockOnExceed: true, Providers: []budget.ProviderBudget{{Provider: "codex", MonthlyUSD: 1}}}); e != nil {
		t.Fatal(e)
	}
	r = startGraph(t, s, store, Graph{Nodes: []Node{{ID: "budget", Kind: "budget_gate", Params: json.RawMessage(`{"provider":" codex "}`)}}})
	got = awaitWorkflow(t, store, r.ID)
	awaitOwnedExit(t, s, r.ID)
	if got.Status != RunSuccess {
		t.Fatal("explicit source provider must retain whitespace", got)
	}
	r = startGraph(t, s, store, Graph{Nodes: []Node{{ID: "budget", Kind: "budget_gate"}}})
	got = awaitWorkflow(t, store, r.ID)
	awaitOwnedExit(t, s, r.ID)
	if got.Status != RunError || got.Nodes[0].Error == nil || !strings.Contains(*got.Nodes[0].Error, "provider resolver unavailable") {
		t.Fatal(got)
	}
}
func TestApprovalParkDoesNotSpendTenHourBudgetOrPermitWait(t *testing.T) {
	t.Parallel()
	clock := newFakeClock()
	s, store := clockService(t, clock, 1, fixtureBudgetRows{})
	g := approvalGraph()
	g.Nodes[0].Params = json.RawMessage(`{"timeout_s":259200}`)
	r := startGraph(t, s, store, g)
	waitingGateReady(t, s, store, r.ID)
	eventually(t, func() bool { return clock.hasTimer(30 * time.Second) })
	clock.advance(48 * time.Hour)
	time.Sleep(time.Millisecond)
	got, _ := store.GetRun(context.Background(), r.ID)
	if got.Status != RunRunning {
		t.Fatal("park consumed10h active budget", got)
	}
	other := startGraph(t, s, store, delayGraph())
	eventually(t, func() bool { return clock.hasTimer(10 * time.Second) })
	decide(t, s, store, r.ID, true)
	eventually(t, func() bool { return s.RuntimeCounts().Queued == 1 })
	s.mu.Lock()
	b := s.budgets[r.ID]
	s.mu.Unlock()
	b.mu.Lock()
	remainingBefore := b.deadline.Sub(b.pausedAt)
	b.mu.Unlock()
	clock.advance(2 * time.Hour)
	_ = awaitWorkflow(t, store, other.ID)
	got = awaitWorkflow(t, store, r.ID)
	awaitOwnedExit(t, s, r.ID)
	if got.Status != RunSuccess || remainingBefore != 10*time.Hour {
		t.Fatal(got, remainingBefore)
	}
}

func TestImplicitBudgetProviderResolvedAtRunStartOnce(t *testing.T) {
	t.Parallel()
	clock := newFakeClock()
	s, store := clockService(t, clock, 1, fixtureBudgetRows{rows: []reportmodel.SessionTotals{{WorkspaceID: "w", Provider: "codex", CostUSD: 2}}})
	ctx := context.Background()
	if e := settings.New(store.db).Put(ctx, "default_provider", json.RawMessage(`"claude"`)); e != nil {
		t.Fatal(e)
	}
	if e := s.o.Budget.(*budget.Service).SaveConfig(ctx, budget.Config{Enforce: true, BlockOnExceed: true, Providers: []budget.ProviderBudget{{Provider: "codex", MonthlyUSD: 1}}}); e != nil {
		t.Fatal(e)
	}
	g := Graph{Nodes: []Node{{ID: "delay", Kind: "delay", Params: json.RawMessage(`{"ms":10000}`)}, {ID: "gate", Kind: "budget_gate"}}, Edges: []Edge{{ID: "next", Source: "delay", Target: "gate"}}}
	r := startGraph(t, s, store, g)
	eventually(t, func() bool { return clock.hasTimer(10 * time.Second) })
	if e := settings.New(store.db).Put(ctx, "default_provider", json.RawMessage(`"codex"`)); e != nil {
		t.Fatal(e)
	}
	clock.advance(10 * time.Second)
	got := awaitWorkflow(t, store, r.ID)
	awaitOwnedExit(t, s, r.ID)
	if got.Status != RunSuccess {
		t.Fatal("run default changed between nodes", got)
	}
}

type counterfeitBudget struct{}

func (counterfeitBudget) CheckBudget(context.Context, string, string) budget.Verdict {
	return budget.Verdict{}
}
func TestBudgetGateRefusesAllowAllCallbackAuthority(t *testing.T) {
	t.Parallel()
	s, store := clockService(t, nil, 1, fixtureBudgetRows{})
	s.o.Budget = counterfeitBudget{}
	r := startGraph(t, s, store, Graph{Nodes: []Node{{ID: "gate", Kind: "budget_gate", Params: json.RawMessage(`{"provider":"codex"}`)}}})
	got := awaitWorkflow(t, store, r.ID)
	awaitOwnedExit(t, s, r.ID)
	if got.Status != RunError || got.Nodes[0].Error == nil || !strings.Contains(*got.Nodes[0].Error, "requires the actual usage budget service") {
		t.Fatal(got)
	}
}

func TestLiveParkedApprovalRecoversFromSamePrivateState(t *testing.T) {
	t.Parallel()
	s, store := clockService(t, nil, 1, fixtureBudgetRows{})
	g := Graph{Nodes: []Node{{ID: "first", Kind: "transform", Name: "First", Params: json.RawMessage(`{"json":{"preserved":true}}`)}, {ID: "gate", Kind: "human_approval"}, {ID: "after", Kind: "log"}}, Edges: []Edge{{ID: "a", Source: "first", Target: "gate"}, {ID: "b", Source: "gate", Target: "after"}}}
	r := startGraph(t, s, store, g)
	waitingGateReady(t, s, store, r.ID)
	path := filepath.Join(s.o.DataDir, "workflow-context", r.ID, "step1-first.md")
	before, e := os.Stat(path)
	if e != nil {
		t.Fatal(e)
	}
	s.Close()
	paused, e := store.GetRun(context.Background(), r.ID)
	if e != nil || !paused.WaitingApproval || paused.Status != RunRunning {
		t.Fatal(paused, e)
	}
	o := s.o
	o.Lifecycle = context.Background()
	next, e := NewService(o)
	if e != nil {
		t.Fatal(e)
	}
	defer next.Close()
	if next.RuntimeCounts() != (RuntimeCounts{}) {
		t.Fatal("constructor auto-started copied rows")
	}
	resumed, failed, e := next.Recover(context.Background())
	if e != nil || resumed != 1 || failed != 0 {
		t.Fatal(resumed, failed, e)
	}
	again := waitingGateReady(t, next, store, r.ID)
	if again.ResumeAttempts != 0 {
		t.Fatal("parked approval spent resume cap", again)
	}
	decide(t, next, store, r.ID, true)
	got := awaitWorkflow(t, store, r.ID)
	awaitOwnedExit(t, next, r.ID)
	after, e := os.Stat(path)
	if e != nil || !before.ModTime().Equal(after.ModTime()) || got.Status != RunSuccess {
		t.Fatal("prefix was replayed", got, e)
	}
}
func TestResolvedProviderDoesNotReloadWorkspaceBeforeBudgetNode(t *testing.T) {
	t.Parallel()
	clock := newFakeClock()
	s, store := clockService(t, clock, 1, fixtureBudgetRows{})
	g := Graph{Nodes: []Node{{ID: "delay", Kind: "delay", Params: json.RawMessage(`{"ms":10000}`)}, {ID: "gate", Kind: "budget_gate"}}, Edges: []Edge{{ID: "a", Source: "delay", Target: "gate"}}}
	r := startGraph(t, s, store, g)
	eventually(t, func() bool { return clock.hasTimer(10 * time.Second) })
	if e := store.db.WithWrite(context.Background(), func(tx *sql.Tx) error {
		_, e := tx.Exec("UPDATE workspaces SET settings_json='invalid' WHERE id='w'")
		return e
	}); e != nil {
		t.Fatal(e)
	}
	clock.advance(10 * time.Second)
	got := awaitWorkflow(t, store, r.ID)
	awaitOwnedExit(t, s, r.ID)
	if got.Status != RunSuccess {
		t.Fatal("resolved run default reloaded mutable workspace", got)
	}
}
