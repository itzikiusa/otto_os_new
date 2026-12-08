package workflows

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"otto/internal/events"
	"otto/internal/usage/budget"
	"otto/internal/usage/reportmodel"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fixtureSpend struct{}

func (fixtureSpend) SessionTotals(context.Context, uint32, bool) ([]reportmodel.SessionTotals, error) {
	return []reportmodel.SessionTotals{}, nil
}
func (fixtureSpend) SessionTotalsForBudget(context.Context, uint32, bool) ([]reportmodel.SessionTotals, error) {
	return []reportmodel.SessionTotals{}, nil
}
func (fixtureSpend) SessionTotalsBackground(context.Context, uint32, bool) ([]reportmodel.SessionTotals, bool) {
	return []reportmodel.SessionTotals{}, true
}
func workflowService(t *testing.T) (*Service, *Store, *events.Subscription, string) {
	t.Helper()
	store, db := workflowDB(t)
	bus, e := events.NewBus(256)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	sub := bus.Subscribe()
	t.Cleanup(sub.Close)
	budgets, e := budget.New(db, fixtureSpend{})
	if e != nil {
		t.Fatal(e)
	}
	dir := t.TempDir()
	s, e := NewService(unitServiceOptions(ServiceOptions{Store: store, Triggers: NewTriggersStore(db), Progress: NewProgressStore(db), Workspaces: workspaces.New(db), Budget: budgets, Events: bus, DataDir: dir, Lifecycle: context.Background(), MaxParallelRuns: 1}))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	return s, store, sub, dir
}
func awaitWorkflow(t *testing.T, s *Store, id string) WorkflowRun {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		r, e := s.GetRun(context.Background(), id)
		if e != nil {
			t.Fatal(e)
		}
		if r.Status == RunSuccess || r.Status == RunError || r.Status == RunCanceled {
			return r
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("run did not settle")
	return WorkflowRun{}
}
func TestServicePersistsRealPureDriverFilesBranchesAndEvents(t *testing.T) {
	t.Parallel()
	s, store, sub, dir := workflowService(t)
	ctx := context.Background()
	g := Graph{Nodes: []Node{{ID: "start", Kind: "manual_trigger", Name: "Start", Params: json.RawMessage(`{"msg":"seed"}`)}, {ID: "patch", Kind: "transform", Name: "Patch", Params: json.RawMessage(`{"json":{"ok":true}}`)}, {ID: "check", Kind: "condition", Name: "Check", Params: json.RawMessage(`{"expr":"ok"}`)}, {ID: "yes", Kind: "log", Name: "Yes"}, {ID: "no", Kind: "log", Name: "No"}}, Edges: []Edge{{ID: "a", Source: "start", Target: "patch"}, {ID: "b", Source: "patch", Target: "check"}, {ID: "c", Source: "check", Target: "yes", Condition: strPtr("output.result")}, {ID: "d", Source: "check", Target: "no", Condition: strPtr("!output.result")}}}
	wf, e := store.Create(ctx, "w", "Pure", "", "rules", g, "u")
	if e != nil {
		t.Fatal(e)
	}
	r, e := s.Start(ctx, StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", CreatedBy: strPtr("u"), Input: json.RawMessage(`{"msg":"ask"}`)})
	if e != nil {
		t.Fatal(e)
	}
	final := awaitWorkflow(t, store, r.ID)
	awaitOwnedExit(t, s, r.ID)
	if final.Status != RunSuccess || len(final.Nodes) != 5 || final.Nodes[3].Status != NodeSuccess || final.Nodes[4].Status != NodeSkipped {
		t.Fatal(final)
	}
	if !strings.Contains(string(final.Nodes[1].Output), `"ok":true`) {
		t.Fatal(final.Nodes[1])
	}
	b, e := os.ReadFile(filepath.Join(dir, "workflow-context", r.ID, FinalOutputFile))
	if e != nil || !strings.Contains(string(b), "Patch") && !strings.Contains(string(b), "Check") {
		t.Fatal(string(b), e)
	}
	found := false
	for {
		ev, e := sub.TryRecv()
		if e != nil {
			break
		}
		if w, ok := ev.(events.WorkflowRunUpdated); ok && w.RunID == r.ID && w.Status == "success" {
			found = true
			if w.Rev != final.Rev {
				t.Fatal(w, final.Rev)
			}
		}
	}
	if !found {
		t.Fatal("no actual terminal bus event")
	}
}
func TestServiceOwnedAdmissionSurvivesDisconnectAndCloseRejectsNew(t *testing.T) {
	t.Parallel()
	s, store, _, _ := workflowService(t)
	ctx := context.Background()
	wf, e := store.Create(ctx, "w", "A", "", "", Graph{Nodes: []Node{{ID: "s", Kind: "manual_trigger"}, {ID: "l", Kind: "log"}}, Edges: []Edge{{ID: "a", Source: "s", Target: "l"}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	request, cancel := context.WithCancel(ctx)
	r, e := s.Start(request, StartRequest{WorkflowID: wf.ID, WorkspaceID: "w"})
	if e != nil {
		t.Fatal(e)
	}
	cancel()
	got := awaitWorkflow(t, store, r.ID)
	awaitOwnedExit(t, s, r.ID)
	if got.Status != RunSuccess {
		t.Fatal(got)
	}
	s.Close()
	if _, e = s.Start(ctx, StartRequest{WorkflowID: wf.ID, WorkspaceID: "w"}); e == nil {
		t.Fatal("admitted after close")
	}
	if _, e = NewService(ServiceOptions{}); e == nil {
		t.Fatal("nil dependencies accepted")
	}
}
func TestServiceUnsupportedNodeErrorsRatherThanHappyReply(t *testing.T) {
	t.Parallel()
	s, store, _, _ := workflowService(t)
	ctx := context.Background()
	wf, e := store.Create(ctx, "w", "A", "", "", Graph{Nodes: []Node{{ID: "external", Kind: "broker_peek", Params: json.RawMessage(`{"cluster_id":"missing-private-fixture","topic":"unused"}`)}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	r, e := s.Start(ctx, StartRequest{WorkflowID: wf.ID, WorkspaceID: "w"})
	if e != nil {
		t.Fatal(e)
	}
	got := awaitWorkflow(t, store, r.ID)
	awaitOwnedExit(t, s, r.ID)
	if got.Status != RunError || got.Nodes[0].Error == nil || !strings.Contains(*got.Nodes[0].Error, "unsupported") {
		t.Fatal(got)
	}
}
func TestServiceLoopPersistsAndAdoptsActualCheckpoints(t *testing.T) {
	t.Parallel()
	s, store, _, dir := workflowService(t)
	ctx := context.Background()
	g := Graph{Nodes: []Node{{ID: "s", Kind: "manual_trigger"}, {ID: "loop", Kind: "loop", Name: "Iterate", Params: json.RawMessage(`{"max_iterations":3,"until":"iteration == 2","steps":[{"kind":"transform","name":"Patch","params":{"json":{"value":7}}},{"kind":"log","name":"Log"}]}`)}, {ID: "l", Kind: "log"}}, Edges: []Edge{{ID: "a", Source: "s", Target: "loop"}, {ID: "b", Source: "loop", Target: "l"}}}
	wf, e := store.Create(ctx, "w", "Loop", "", "", g, "u")
	if e != nil {
		t.Fatal(e)
	}
	r, e := s.Start(ctx, StartRequest{WorkflowID: wf.ID, WorkspaceID: "w"})
	if e != nil {
		t.Fatal(e)
	}
	got := awaitWorkflow(t, store, r.ID)
	awaitOwnedExit(t, s, r.ID)
	if got.Status != RunSuccess || !strings.Contains(string(got.Nodes[1].Output), `"iterations":2`) {
		t.Fatal(got)
	}
	cps, e := store.Checkpoints(ctx, r.ID)
	if e != nil || len(cps) != 5 {
		t.Fatal(cps, e)
	}
	for _, cp := range cps {
		if cp.Status != NodeSuccess || cp.Attempts != 1 {
			t.Fatal(cp)
		}
	}
	path := filepath.Join(dir, "workflow-context", r.ID, "step2-patch-iter2.md")
	if _, e = os.Stat(path); e != nil {
		t.Fatal(e)
	}
	r, e = s.RetryNode(ctx, RetryRequest{RunID: r.ID, NodeID: "loop", IncludeDownstream: true})
	if e != nil {
		t.Fatal(e)
	}
	got = awaitWorkflow(t, store, r.ID)
	awaitOwnedExit(t, s, r.ID)
	if got.Status != RunSuccess {
		t.Fatal(got)
	}
	cps, e = store.Checkpoints(ctx, r.ID)
	if e != nil || len(cps) != 5 {
		t.Fatal(cps, e)
	}
	for _, cp := range cps {
		if cp.Attempts != 1 {
			t.Fatal("replayed authoritative checkpoint", cp)
		}
	}
}
func awaitOwnedExit(t *testing.T, s *Service, id string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		owned := s.owned[id]
		s.mu.Unlock()
		if !owned {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("driver did not join")
}
func TestServiceRetryAttemptIsPersistedBeforeCancelableBackoff(t *testing.T) {
	t.Parallel()
	s, store, sub, _ := workflowService(t)
	ctx := context.Background()
	wf, e := store.Create(ctx, "w", "Retry", "", "", Graph{Nodes: []Node{{ID: "bad", Kind: "condition", Params: json.RawMessage(`{"expr":"1 / 0"}`), Retry: &RetryPolicy{MaxAttempts: 2, BackoffMS: 1000, Factor: 1}}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	r, e := s.Start(ctx, StartRequest{WorkflowID: wf.ID, WorkspaceID: "w"})
	if e != nil {
		t.Fatal(e)
	}
	deadline, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	seen := false
	for !seen {
		ev, e := sub.Recv(deadline)
		if e != nil {
			t.Fatal(e)
		}
		if w, ok := ev.(events.WorkflowRunUpdated); ok && w.RunID == r.ID && w.NodeID != nil {
			got, e := store.GetRun(ctx, r.ID)
			if e != nil {
				t.Fatal(e)
			}
			if got.Nodes[0].Attempts != nil && *got.Nodes[0].Attempts == 1 {
				seen = true
			}
		}
	}
	if _, e = s.Cancel(ctx, r.ID); e != nil {
		t.Fatal(e)
	}
	awaitOwnedExit(t, s, r.ID)
	got, e := store.GetRun(ctx, r.ID)
	if e != nil || got.Status != RunCanceled || got.Nodes[0].Status != NodeSkipped {
		t.Fatal(got, e)
	}
}
func waitAttemptEvent(t *testing.T, sub *events.Subscription, id string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		ev, e := sub.Recv(ctx)
		if e != nil {
			t.Fatal(e)
		}
		if w, ok := ev.(events.WorkflowRunUpdated); ok && w.RunID == id && w.NodeID != nil && w.Node != nil && strings.Contains(string(*w.Node), `"attempts":1`) {
			return
		}
	}
}
func TestServiceQueuedCancelReleasesOwnershipAndPreservesFIFO(t *testing.T) {
	t.Parallel()
	s, store, sub, _ := workflowService(t)
	ctx := context.Background()
	block, e := store.Create(ctx, "w", "Block", "", "", Graph{Nodes: []Node{{ID: "bad", Kind: "condition", Params: json.RawMessage(`{"expr":"1 / 0"}`), Retry: &RetryPolicy{MaxAttempts: 1, BackoffMS: 60000, Factor: 1}}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	pure, e := store.Create(ctx, "w", "Pure", "", "", Graph{Nodes: []Node{{ID: "log", Kind: "log"}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	first, e := s.Start(ctx, StartRequest{WorkflowID: block.ID, WorkspaceID: "w"})
	if e != nil {
		t.Fatal(e)
	}
	waitAttemptEvent(t, sub, first.ID)
	second, e := s.Start(ctx, StartRequest{WorkflowID: pure.ID, WorkspaceID: "w"})
	if e != nil {
		t.Fatal(e)
	}
	third, e := s.Start(ctx, StartRequest{WorkflowID: pure.ID, WorkspaceID: "w"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Cancel(ctx, second.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = s.RetryNode(ctx, RetryRequest{RunID: second.ID, NodeID: "log"}); e != nil {
		t.Fatal("canceled waiter still owns driver", e)
	}
	if _, e = s.Cancel(ctx, first.ID); e != nil {
		t.Fatal(e)
	}
	awaitOwnedExit(t, s, first.ID)
	if r := awaitWorkflow(t, store, third.ID); r.Status != RunSuccess {
		t.Fatal(r)
	}
	awaitOwnedExit(t, s, third.ID)
	if r := awaitWorkflow(t, store, second.ID); r.Status != RunSuccess {
		t.Fatal(r)
	}
	awaitOwnedExit(t, s, second.ID)
	order := []string{}
	seen := map[string]bool{}
	for {
		ev, e := sub.TryRecv()
		if e != nil {
			break
		}
		if w, ok := ev.(events.WorkflowRunUpdated); ok && w.Status == "running" && (w.RunID == second.ID || w.RunID == third.ID) && !seen[w.RunID] {
			seen[w.RunID] = true
			order = append(order, w.RunID)
		}
	}
	if len(order) != 2 || order[0] != third.ID || order[1] != second.ID {
		t.Fatal("FIFO reentry", order)
	}
}
func TestServiceCloseJoinsBackoffAndLeavesDurableInterruptedQueue(t *testing.T) {
	t.Parallel()
	s, store, sub, _ := workflowService(t)
	ctx := context.Background()
	wf, e := store.Create(ctx, "w", "Block", "", "", Graph{Nodes: []Node{{ID: "bad", Kind: "condition", Params: json.RawMessage(`{"expr":"1 / 0"}`), Retry: &RetryPolicy{MaxAttempts: 1, BackoffMS: 60000, Factor: 1}}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	first, e := s.Start(ctx, StartRequest{WorkflowID: wf.ID, WorkspaceID: "w"})
	if e != nil {
		t.Fatal(e)
	}
	waitAttemptEvent(t, sub, first.ID)
	second, e := s.Start(ctx, StartRequest{WorkflowID: wf.ID, WorkspaceID: "w"})
	if e != nil {
		t.Fatal(e)
	}
	start := time.Now()
	s.Close()
	if time.Since(start) > 2*time.Second {
		t.Fatal("Close waited for retry timer")
	}
	a, e := store.GetRun(ctx, first.ID)
	if e != nil || a.Status != RunRunning {
		t.Fatal("shutdown falsified run outcome", a, e)
	}
	b, e := store.GetRun(ctx, second.ID)
	if e != nil || b.Status != RunPending || len(b.Nodes) != 0 {
		t.Fatal("queue lost", b, e)
	}
}
func TestServiceCloseCancelsBlockedAdmissionBeforeJoining(t *testing.T) {
	t.Parallel()
	s, store, _, _ := workflowService(t)
	ctx := context.Background()
	wf, e := store.Create(ctx, "w", "A", "", "", Graph{Nodes: []Node{{ID: "log", Kind: "log"}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	held, release, holdDone := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		holdDone <- store.db.WithWrite(ctx, func(*sql.Tx) error { close(held); <-release; return nil })
	}()
	<-held
	result := make(chan error, 1)
	go func() { _, e := s.Start(ctx, StartRequest{WorkflowID: wf.ID, WorkspaceID: "w"}); result <- e }()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		busy := s.admitting
		s.mu.Unlock()
		if busy > 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	closed := make(chan struct{})
	go func() { s.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		close(release)
		<-holdDone
		<-closed
		t.Fatal("shutdown blocked behind caller admission")
	}
	close(release)
	<-holdDone
	if e := <-result; e == nil {
		t.Fatal("blocked admission survived service shutdown")
	}
}
func TestServiceRecoveryReusesPersistedScopeAndFailsUnknownEffects(t *testing.T) {
	t.Parallel()
	s, store, _, _ := workflowService(t)
	ctx := context.Background()
	wf, e := store.Create(ctx, "w", "Resume", "", "", Graph{Nodes: []Node{{ID: "a", Kind: "transform", Params: json.RawMessage(`{"json":{"a":1}}`)}, {ID: "b", Kind: "log"}}, Edges: []Edge{{ID: "ab", Source: "a", Target: "b"}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	r, e := store.CreateRun(ctx, wf.ID, "w", nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	states := []NodeRunState{{NodeID: "a", Status: NodeSuccess, Output: json.RawMessage(`{"a":99}`)}, {NodeID: "b", Status: NodeRunning}}
	if _, e = store.UpdateRun(ctx, r.ID, RunRunning, states, nil, false); e != nil {
		t.Fatal(e)
	}
	resumed, settled, e := s.Recover(ctx)
	if e != nil || resumed != 1 || settled != 0 {
		t.Fatal(resumed, settled, e)
	}
	got := awaitWorkflow(t, store, r.ID)
	awaitOwnedExit(t, s, r.ID)
	if got.Status != RunSuccess || string(got.Nodes[0].Output) != `{"a":99}` || got.ResumeAttempts != 1 {
		t.Fatal(got)
	}
	side, e := store.Create(ctx, "w", "Unknown", "", "", Graph{Nodes: []Node{{ID: "http", Kind: "http_request", Params: json.RawMessage(`{"url":"https://example.invalid"}`)}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	unknown, e := store.CreateRun(ctx, side.ID, "w", nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = store.UpdateRun(ctx, unknown.ID, RunRunning, []NodeRunState{{NodeID: "http", Status: NodeRunning}}, nil, false); e != nil {
		t.Fatal(e)
	}
	resumed, settled, e = s.Recover(ctx)
	if e != nil || resumed != 0 || settled != 1 {
		t.Fatal(resumed, settled, e)
	}
	failed, e := store.GetRun(ctx, unknown.ID)
	if e != nil || failed.Status != RunError || failed.Nodes[0].Status != NodeError || failed.Error == nil || !strings.Contains(*failed.Error, "unknown") {
		t.Fatal(failed, e)
	}
}
func TestServiceExternalStoreCancelWakesQueuedWaiter(t *testing.T) {
	t.Parallel()
	s, store, sub, _ := workflowService(t)
	ctx := context.Background()
	wf, e := store.Create(ctx, "w", "Block", "", "", Graph{Nodes: []Node{{ID: "bad", Kind: "condition", Params: json.RawMessage(`{"expr":"1 / 0"}`), Retry: &RetryPolicy{MaxAttempts: 1, BackoffMS: 60000, Factor: 1}}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	first, e := s.Start(ctx, StartRequest{WorkflowID: wf.ID, WorkspaceID: "w"})
	if e != nil {
		t.Fatal(e)
	}
	waitAttemptEvent(t, sub, first.ID)
	queued, e := s.Start(ctx, StartRequest{WorkflowID: wf.ID, WorkspaceID: "w"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = store.RequestCancel(ctx, queued.ID); e != nil {
		t.Fatal(e)
	}
	awaitOwnedExit(t, s, queued.ID)
	if _, e = store.RequestCancel(ctx, first.ID); e != nil {
		t.Fatal(e)
	}
	awaitOwnedExit(t, s, first.ID)
}
func TestServicePublishesStepRepoReferencesToContextRegistry(t *testing.T) {
	t.Parallel()
	s, store, _, dir := workflowService(t)
	ctx := context.Background()
	wf, e := store.Create(ctx, "w", "Refs", "", "", Graph{Nodes: []Node{{ID: "t", Kind: "transform", Params: json.RawMessage(`{"json":{"repo_id":"R","base":"main","worktree":"/fixture/one","repos":[{"repo_id":"R2","worktree":"/fixture/two","base":"develop"}]}}`)}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	r, e := s.Start(ctx, StartRequest{WorkflowID: wf.ID, WorkspaceID: "w"})
	if e != nil {
		t.Fatal(e)
	}
	got := awaitWorkflow(t, store, r.ID)
	awaitOwnedExit(t, s, r.ID)
	if got.Status != RunSuccess {
		t.Fatal(got)
	}
	raw, e := os.ReadFile(filepath.Join(dir, "workflow-context", r.ID, "repos.json"))
	if e != nil {
		t.Fatal(e)
	}
	var refs []RepoEntry
	if e = json.Unmarshal(raw, &refs); e != nil || len(refs) != 2 || refs[0].RepoID == nil || *refs[0].RepoID != "R" || refs[1].RepoID == nil || *refs[1].RepoID != "R2" {
		t.Fatal(string(raw), e)
	}
}
func TestServiceRetryReconstructsSkippedUpstreamPoison(t *testing.T) {
	t.Parallel()
	s, store, _, _ := workflowService(t)
	ctx := context.Background()
	wf, e := store.Create(ctx, "w", "Poison", "", "", Graph{Nodes: []Node{{ID: "bad", Kind: "condition", Params: json.RawMessage(`{"expr":"1/0"}`)}, {ID: "mid", Kind: "log"}, {ID: "tail", Kind: "log"}}, Edges: []Edge{{ID: "a", Source: "bad", Target: "mid"}, {ID: "b", Source: "mid", Target: "tail"}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	r, e := s.Start(ctx, StartRequest{WorkflowID: wf.ID, WorkspaceID: "w"})
	if e != nil {
		t.Fatal(e)
	}
	_ = awaitWorkflow(t, store, r.ID)
	awaitOwnedExit(t, s, r.ID)
	if _, e = s.RetryNode(ctx, RetryRequest{RunID: r.ID, NodeID: "tail"}); e != nil {
		t.Fatal(e)
	}
	got := awaitWorkflow(t, store, r.ID)
	awaitOwnedExit(t, s, r.ID)
	if got.Status != RunError || len(got.Nodes[2].Logs) != 1 || got.Nodes[2].Logs[0] != "skipped (upstream did not succeed)" {
		t.Fatal("adopted branch lost upstream failure", got)
	}
}
func TestServiceLoopNullMaxIterationsUsesSourceDefaultThree(t *testing.T) {
	t.Parallel()
	s, store, _, _ := workflowService(t)
	ctx := context.Background()
	wf, e := store.Create(ctx, "w", "Null loop limit", "", "", Graph{Nodes: []Node{{ID: "loop", Kind: "loop", Params: json.RawMessage(`{"max_iterations":null,"steps":[{"kind":"log"}]}`)}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	r, e := s.Start(ctx, StartRequest{WorkflowID: wf.ID, WorkspaceID: "w"})
	if e != nil {
		t.Fatal(e)
	}
	got := awaitWorkflow(t, store, r.ID)
	awaitOwnedExit(t, s, r.ID)
	if got.Status != RunSuccess || !strings.Contains(string(got.Nodes[0].Output), `"iterations":3`) {
		t.Fatal("null is not u64 zero", got)
	}
}
