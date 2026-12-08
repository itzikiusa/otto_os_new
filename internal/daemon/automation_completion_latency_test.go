package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/automation"
	"otto/internal/workflows"
	"testing"
	"time"
)

func TestAutomationScheduledActualLogWorkflowCompletionHasNoPollingFloor(t *testing.T) {
	f := newAutomationHostFixture(t)
	ctx := context.Background()
	ws := f.base.session.WorkspaceID
	wf, err := f.options.Workflows.store.Create(ctx, ws, "actual completion latency", "", "", workflows.Graph{Nodes: []workflows.Node{{ID: "start", Kind: "manual_trigger"}, {ID: "log", Kind: "log"}}, Edges: []workflows.Edge{{ID: "next", Source: "start", Target: "log"}}}, f.base.usageHostFixture.owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	tasks := automation.NewScheduledTasksRepo(f.base.store)
	input := automation.DefaultScheduledTask(ws, "actual completion latency")
	input.Kind = "workflow"
	input.WorkflowID = &wf.ID
	input.CreatedBy = &f.base.usageHostFixture.owner.ID
	input.Schedule = json.RawMessage(`{"cadence":"once","run_at":"2000-01-01T00:00:00Z"}`)
	task, err := tasks.Create(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	run, err := f.runtime.scheduled.SpawnRun(ctx, task, "manual")
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		row, e := tasks.GetRun(ctx, run.ID)
		if e != nil {
			t.Fatal(e)
		}
		if row.Status == "ok" {
			if row.WorkflowRunID == nil || row.ReportPath == nil || row.Attempts != 1 {
				t.Fatal("actual durable handoff/report absent", row)
			}
			child, e := f.options.Workflows.store.GetRun(ctx, *row.WorkflowRunID)
			if e != nil || child.Status != workflows.RunSuccess {
				t.Fatal(child, e)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("real log workflow retained2s polling floor: %+v", row)
		}
		time.Sleep(time.Millisecond)
	}
}
