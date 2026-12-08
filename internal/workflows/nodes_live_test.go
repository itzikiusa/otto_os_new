package workflows

import (
	"context"
	"encoding/json"
	"otto/internal/settings"
	"strings"
	"testing"
	"time"
)

func startGraph(t *testing.T, s *Service, store *Store, g Graph) WorkflowRun {
	t.Helper()
	wf, e := store.Create(context.Background(), "w", "node fixture", "", "", g, "u")
	if e != nil {
		t.Fatal(e)
	}
	r, e := s.Start(context.Background(), StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", CreatedBy: ptrString("u"), Input: json.RawMessage(`{"actual":true}`)})
	if e != nil {
		t.Fatal(e)
	}
	return r
}
func TestActualDelaySleepsAndPassesInput(t *testing.T) {
	t.Parallel()
	s, store, _, _ := workflowService(t)
	start := time.Now()
	r := startGraph(t, s, store, Graph{Nodes: []Node{{ID: "delay", Kind: "delay", Params: json.RawMessage(`{"ms":120}`)}}})
	got := awaitWorkflow(t, store, r.ID)
	awaitOwnedExit(t, s, r.ID)
	if got.Status != RunSuccess || time.Since(start) < 80*time.Millisecond || string(got.Nodes[0].Output) != `{"actual":true}` || !strings.Contains(strings.Join(got.Nodes[0].Logs, "|"), "waited 120ms") {
		t.Fatal(got, time.Since(start))
	}
}
func TestActualBudgetGateUnderBudgetAndUnreadableConfig(t *testing.T) {
	t.Parallel()
	s, store, _, _ := workflowService(t)
	g := Graph{Nodes: []Node{{ID: "gate", Kind: "budget_gate", Params: json.RawMessage(`{"provider":"codex"}`)}, {ID: "after", Kind: "log"}}, Edges: []Edge{{ID: "next", Source: "gate", Target: "after"}}}
	r := startGraph(t, s, store, g)
	got := awaitWorkflow(t, store, r.ID)
	awaitOwnedExit(t, s, r.ID)
	if got.Status != RunSuccess || !strings.Contains(string(got.Nodes[0].Output), `"blocked":false`) {
		t.Fatal(got)
	}
	if e := settings.New(store.db).Put(context.Background(), "usage_budgets", json.RawMessage(`{"enforce":"yes please"}`)); e != nil {
		t.Fatal(e)
	}
	r = startGraph(t, s, store, g)
	got = awaitWorkflow(t, store, r.ID)
	awaitOwnedExit(t, s, r.ID)
	if got.Status != RunError || got.Nodes[1].Status != NodeSkipped || got.Nodes[0].Error == nil || strings.Contains(*got.Nodes[0].Error, "unsupported") {
		t.Fatal(got)
	}
}
func awaitApproval(t *testing.T, store *Store, id string) WorkflowRun {
	t.Helper()
	end := time.Now().Add(5 * time.Second)
	for time.Now().Before(end) {
		r, e := store.GetRun(context.Background(), id)
		if e != nil {
			t.Fatal(e)
		}
		if r.WaitingApproval {
			return r
		}
		if r.Status == RunError || r.Status == RunSuccess {
			t.Fatal("gate did not actually wait", r)
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("gate did not open")
	return WorkflowRun{}
}
func TestActualHumanApprovalWaitsForPersistedDecision(t *testing.T) {
	t.Parallel()
	s, store, _, _ := workflowService(t)
	r := startGraph(t, s, store, Graph{Nodes: []Node{{ID: "gate", Kind: "human_approval"}, {ID: "after", Kind: "log"}}, Edges: []Edge{{ID: "next", Source: "gate", Target: "after"}}})
	waiting := awaitApproval(t, store, r.ID)
	if waiting.Status != RunRunning || waiting.ApprovalNodeID == nil || *waiting.ApprovalNodeID != "gate" {
		t.Fatal(waiting)
	}
	rev, e := store.RecordApproval(context.Background(), r.ID, "gate", ptrString("u"), "reviewed", nil)
	if e != nil {
		t.Fatal(e)
	}
	s.emit(WorkflowRun{ID: r.ID, WorkspaceID: "w", Status: RunRunning, Rev: rev}, &NodeRunState{NodeID: "gate"})
	got := awaitWorkflow(t, store, r.ID)
	awaitOwnedExit(t, s, r.ID)
	if got.Status != RunSuccess || got.WaitingApproval || !strings.Contains(string(got.Nodes[0].Output), `"approved_by":"u"`) {
		t.Fatal(got)
	}
}
