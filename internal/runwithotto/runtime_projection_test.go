package runwithotto

import (
	"context"
	"otto/internal/events"
	"otto/internal/workgraph"
	"testing"
	"time"
)

func TestActualRunProjectionUsesSharedEventAndWorkgraphRows(t *testing.T) {
	s, db, run, _ := runFixture(t)
	bus, e := events.NewBus(16)
	if e != nil {
		t.Fatal(e)
	}
	defer bus.Close()
	subscription := bus.Subscribe()
	defer subscription.Close()
	run.Status = StatusAwaitingApproval
	run.Goal = "Actual goal"
	branch := "otto-run/private"
	owner := "origin-user"
	summary := "Result"
	run.Branch = &branch
	run.OriginUser = &owner
	run.ResultSummary = &summary
	run.RepoID = nil
	runtime := &Runtime{o: RuntimeOptions{Service: s, Events: bus, Workgraph: workgraph.New(workgraph.NewRepo(db), bus)}}
	runtime.emit(run)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	event, e := subscription.Recv(ctx)
	if e != nil {
		t.Fatal(e)
	}
	updated, ok := event.(events.OttoRunUpdated)
	if !ok || updated.RunID != run.ID || updated.WorkspaceID != run.WorkspaceID || updated.Status != "awaiting_approval" {
		t.Fatal(event)
	}
	runtime.project(ctx, run)
	var title, goal, status, kind, actor, storedOwner, storedBranch, started, result string
	e = db.Reader.QueryRow(`SELECT title,goal,status,kind,owner_kind,owner,branch,started_by_id,result_summary FROM work_items WHERE workspace_id=? AND kind='otto_run' AND source_id=?`, run.WorkspaceID, run.ID).Scan(&title, &goal, &status, &kind, &actor, &storedOwner, &storedBranch, &started, &result)
	if e != nil || title != run.Title || goal != run.Goal || status != string(workgraph.FromSource(workgraph.KindOttoRun, string(run.Status))) || kind != "otto_run" || actor != "system" || storedOwner != owner || storedBranch != branch || started != run.CreatedBy || result != summary {
		t.Fatal(title, goal, status, kind, actor, storedOwner, storedBranch, started, result, e)
	}
}
