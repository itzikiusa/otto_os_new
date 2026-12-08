package apiclient

import (
	"context"
	"encoding/json"
	"testing"
)

func TestDurableRunHeaderStepDeltaAndLegacy(t *testing.T) {
	r := testRepo(t)
	ctx := context.Background()
	run := AutomationRun{ID: "run1", WorkspaceID: "w1", AutomationID: "a1", CreatedBy: "alice", Status: "running", CreatedAt: "2026-01-01T00:00:00Z", DatasetRows: 1, Snapshot: map[string]any{"requests": []any{}}, Report: RunResult{AutomationID: "a1", Steps: []RunStepResult{}}, ResultRows: []uint64{}, ResultIDs: []string{}}
	if err := r.SaveRunHeader(ctx, run); err != nil {
		t.Fatal(err)
	}
	for i := uint64(0); i < 2; i++ {
		step := RunStepResult{RequestID: "q", Name: "Step", OK: i == 0, Assertions: []any{}}
		if err := r.AppendRunStep(ctx, "w1", "run1", i, 0, "stable", step); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.AppendRunStep(ctx, "w1", "run1", 0, 0, "duplicate", RunStepResult{}); err == nil {
		t.Fatal("duplicate step accepted")
	}
	if err := r.AppendRunStep(ctx, "w2", "run1", 2, 0, "foreign", RunStepResult{}); err == nil {
		t.Fatal("foreign run mutated")
	}
	rows, err := r.ListRuns(ctx, "w1", nil, nil)
	if err != nil || len(rows) != 1 || rows[0].StepsTotal == nil || *rows[0].StepsTotal != 2 || *rows[0].StepsPassed != 1 || len(rows[0].Report.Steps) != 0 || rows[0].Snapshot != nil {
		t.Fatal(rows, err)
	}
	after := uint64(1)
	delta, err := r.GetRun(ctx, "w1", "run1", &after)
	if err != nil || len(delta.Report.Steps) != 1 || delta.Snapshot != nil || delta.StepsTotal != nil || len(delta.ResultIDs) != 1 {
		t.Fatal(delta, err)
	}
	full, err := r.GetRun(ctx, "w1", "run1", nil)
	if err != nil || len(full.Report.Steps) != 2 || full.Snapshot == nil {
		t.Fatal(full, err)
	}
	if _, err = r.GetRun(ctx, "w2", "run1", nil); err == nil {
		t.Fatal("foreign run disclosed")
	}
	// Pre-0157 records retain inline results and are read with the same delta shape.
	run.ID = "legacy"
	run.Report.Steps = full.Report.Steps
	run.ResultIDs = full.ResultIDs
	run.ResultRows = full.ResultRows
	b, _ := json.Marshal(run)
	if _, err = r.store.Writer.Exec(`INSERT INTO api_automation_runs(id,workspace_id,automation_id,status,created_at,record_json) VALUES('legacy','w1','a1','running','2026-01-01T00:00:00Z',?)`, string(b)); err != nil {
		t.Fatal(err)
	}
	delta, err = r.GetRun(ctx, "w1", "legacy", &after)
	if err != nil || len(delta.Report.Steps) != 1 || delta.Snapshot != nil {
		t.Fatal(delta, err)
	}
	if err = r.RecoverInterruptedRuns(ctx); err != nil {
		t.Fatal(err)
	}
	full, err = r.GetRun(ctx, "w1", "run1", nil)
	if err != nil || full.Status != "interrupted" || len(full.Report.Steps) != 2 {
		t.Fatal(full, err)
	}
}
