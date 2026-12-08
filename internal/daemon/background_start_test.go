package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/automation"
	"otto/internal/workflows"
	"otto/internal/workspaces"
	"testing"
	"time"
)

func TestApplicationOwnedBackgroundRecoversAndRunsActualLogWorkflow(t *testing.T) {
	t.Parallel()
	f := integrated(t, nil)
	ctx := context.Background()
	owner, _ := seedAccount(t, f, "private-app-background-owner", true)
	ws, e := workspaces.New(f.store).Create(ctx, "Private boot workload", t.TempDir(), owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	wf, e := f.app.workflows.store.Create(ctx, ws.ID, "private boot log", "", "", workflows.Graph{Nodes: []workflows.Node{{ID: "start", Kind: "manual_trigger"}, {ID: "log", Kind: "log"}}, Edges: []workflows.Edge{{ID: "next", Source: "start", Target: "log"}}}, owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	tasks := automation.NewScheduledTasksRepo(f.store)
	input := automation.DefaultScheduledTask(ws.ID, "private due log")
	input.Kind = "workflow"
	input.WorkflowID = &wf.ID
	input.CreatedBy = &owner.ID
	input.Schedule = json.RawMessage(`{"cadence":"once","run_at":"2000-01-01T00:00:00Z"}`)
	due, e := tasks.Create(ctx, input)
	if e != nil {
		t.Fatal(e)
	}
	old := automation.DefaultScheduledTask(ws.ID, "private interrupted")
	old.Enabled = false
	old.CreatedBy = &owner.ID
	oldTask, e := tasks.Create(ctx, old)
	if e != nil {
		t.Fatal(e)
	}
	oldRun, e := tasks.AdmitRun(ctx, oldTask, "manual")
	if e != nil {
		t.Fatal(e)
	}
	if e = f.app.startBackground(ctx); e != nil {
		t.Fatal(e)
	}
	if e = f.app.startBackground(ctx); e != nil {
		t.Fatal(e)
	}
	recovered, e := tasks.GetRun(ctx, oldRun.ID)
	if e != nil || recovered.Status != "error" {
		t.Fatal("source interrupted recovery absent", recovered, e)
	}
	deadline := time.Now().Add(6 * time.Second)
	for {
		runs, e := tasks.ListRuns(ctx, due.ID, 10)
		if e != nil {
			t.Fatal(e)
		}
		if len(runs) == 1 && runs[0].Status == "ok" && runs[0].WorkflowRunID != nil {
			child, e := f.app.workflows.store.GetRun(ctx, *runs[0].WorkflowRunID)
			if e != nil || child.Status != workflows.RunSuccess {
				t.Fatal(child, e)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("actual due workflow did not settle", runs)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
