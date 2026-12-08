package apiclient

import (
	"context"
	"database/sql"
	"math"
	"testing"
)

func TestStorageAndOptInPruneStayWorkspaceScoped(t *testing.T) {
	r := testRepo(t)
	ctx := context.Background()
	err := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		for _, row := range []struct{ id, wid, at string }{{"h1", "w1", "2000-01-01T00:00:00Z"}, {"h2", "w1", "2099-01-01T00:00:00Z"}, {"h3", "w1", "2099-01-01T00:00:00Z"}, {"h4", "w2", "2000-01-01T00:00:00Z"}} {
			if _, e := tx.ExecContext(ctx, "INSERT INTO api_history(id,workspace_id,method,url,request_json,response_json,executed_at) VALUES(?,?,'GET','https://fixture.test',?, ?,?)", row.id, row.wid, `{"x":"日"}`, `{"body":"large"}`, row.at); e != nil {
				return e
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	stats, err := r.StorageStats(ctx, "w1")
	if err != nil || stats.HistoryRows != 3 || stats.HistoryBytes != 3*int64(len(`{"x":"日"}`)+len(`{"body":"large"}`)) {
		t.Fatal(stats, err)
	}
	if n, e := r.PruneHistory(ctx, "w1", 0, 0); e != nil || n != 0 {
		t.Fatal(n, e)
	}
	if n, e := r.PruneHistory(ctx, "w1", 0, math.MaxInt64); e != nil || n != 0 {
		t.Fatal(n, e)
	}
	if n, e := r.PruneHistory(ctx, "w1", 1, 90); e != nil || n != 2 {
		t.Fatal(n, e)
	}
	rows, e := r.ListHistory(ctx, "w1", HistoryQuery{})
	if e != nil || len(rows) != 1 || rows[0].ID != "h3" {
		t.Fatal(rows, e)
	}
	rows, e = r.ListHistory(ctx, "w2", HistoryQuery{})
	if e != nil || len(rows) != 1 {
		t.Fatal(rows, e)
	}
	for _, run := range []AutomationRun{{ID: "r1", WorkspaceID: "w1", AutomationID: "a", Status: "completed"}, {ID: "r2", WorkspaceID: "w1", AutomationID: "a", Status: "failed"}, {ID: "r3", WorkspaceID: "w1", AutomationID: "a", Status: "running"}, {ID: "r4", WorkspaceID: "w2", AutomationID: "a", Status: "completed"}} {
		run.Report.Steps = []RunStepResult{}
		if e = r.SaveRunHeader(ctx, run); e != nil {
			t.Fatal(e)
		}
		if e = r.AppendRunStep(ctx, run.WorkspaceID, run.ID, 0, 0, "s", RunStepResult{Assertions: []any{}}); e != nil {
			t.Fatal(e)
		}
	}
	if n, e := r.PruneRuns(ctx, "w1", "a", 0); e != nil || n != 0 {
		t.Fatal(n, e)
	}
	if n, e := r.PruneRuns(ctx, "w1", "a", 1); e != nil || n != 1 {
		t.Fatal(n, e)
	}
	stats, e = r.StorageStats(ctx, "w1")
	if e != nil || stats.RunRows != 2 || stats.StepRows != 2 || stats.RunBytes <= 0 || stats.MaxRunsPerAutomation != 2 {
		t.Fatal(stats, e)
	}
	var orphan int
	if e = r.store.Reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM api_automation_run_steps WHERE run_id='r1'").Scan(&orphan); e != nil || orphan != 0 {
		t.Fatal(orphan, e)
	}
}

func TestRetentionSettingsRespectSourceIntegerKindsAndBounds(t *testing.T) {
	for _, c := range []struct {
		raw              string
		rows, days, runs int64
	}{
		{`null`, 0, 0, 0}, {`{"api_client":{"history_max_rows":10,"history_max_days":99999999,"automation_runs_keep":4}}`, 10, 36500, 4},
		{`{"api_client":{"history_max_rows":-1,"history_max_days":1.0,"automation_runs_keep":"3"}}`, 0, 0, 0},
		{`{"api_client":{"history_max_rows":18446744073709551615,"history_max_days":-1,"automation_runs_keep":-1}}`, 0, 0, 0},
	} {
		rows, days, runs := RetentionFromSettings(decodeValue(c.raw))
		if rows != c.rows || days != c.days || runs != c.runs {
			t.Fatal(c.raw, rows, days, runs)
		}
	}
}

func TestPruneRunsKeepsNewestCreationTimeWithinULIDMillisecond(t *testing.T) {
	ctx := context.Background()
	r := testRepo(t)
	const (
		oldID       = "01M95Q167VZZZZZZZZZZZZZZZZ"
		newID       = "01M95Q167V0000000000000000"
		activeID    = "01M95Q167V8888888888888888"
		workspaceID = "01M95Q167V1111111111111111"
		otherAutoID = "01M95Q167V2222222222222222"
		oldTime     = "2026-12-06T13:00:00.123100001+00:00"
		newTime     = "2026-12-06T13:00:00.123100009+00:00"
	)
	// Same millisecond and deliberately reversed ULID suffixes. The earlier
	// run also finishes later, so completion order cannot stand in for creation.
	oldFinished := "2026-12-06T13:00:00.124300001+00:00"
	newFinished := "2026-12-06T13:00:00.124200001+00:00"
	for _, run := range []AutomationRun{
		{ID: oldID, WorkspaceID: "w1", AutomationID: "a", Status: "failed", CreatedAt: oldTime, FinishedAt: &oldFinished},
		{ID: newID, WorkspaceID: "w1", AutomationID: "a", Status: "passed", CreatedAt: newTime, FinishedAt: &newFinished},
		{ID: activeID, WorkspaceID: "w1", AutomationID: "a", Status: "running", CreatedAt: "2026-12-06T13:00:00.123900001+00:00"},
		{ID: workspaceID, WorkspaceID: "w2", AutomationID: "a", Status: "passed", CreatedAt: oldTime, FinishedAt: &oldFinished},
		{ID: otherAutoID, WorkspaceID: "w1", AutomationID: "b", Status: "passed", CreatedAt: oldTime, FinishedAt: &oldFinished},
	} {
		if err := r.SaveRunHeader(ctx, run); err != nil {
			t.Fatal(err)
		}
		if err := r.AppendRunStep(ctx, run.WorkspaceID, run.ID, 0, 0, "step-"+run.ID, RunStepResult{Assertions: []any{}}); err != nil {
			t.Fatal(err)
		}
	}
	automation, cursor := "a", oldID
	page, err := r.ListRuns(ctx, "w1", &automation, &cursor)
	if err != nil || len(page) != 2 || page[0].ID != activeID || page[1].ID != newID {
		t.Fatalf("list must continue paging by ID: %+v, %v", page, err)
	}

	if dropped, err := r.PruneRuns(ctx, "w1", automation, 1); err != nil || dropped != 1 {
		t.Fatalf("retention pruned %d, want 1: %v", dropped, err)
	}
	for _, row := range []struct{ wid, id, status string }{
		{"w1", newID, "passed"}, {"w1", activeID, "running"}, {"w2", workspaceID, "passed"}, {"w1", otherAutoID, "passed"},
	} {
		run, err := r.GetRun(ctx, row.wid, row.id, nil)
		if err != nil || run.Status != row.status || len(run.Report.Steps) != 1 ||
			len(run.ResultIDs) != 1 || run.ResultIDs[0] != "step-"+row.id {
			t.Fatalf("retention lost run or step for %s: %+v, %v", row.id, run, err)
		}
	}
	if _, err := r.GetRun(ctx, "w1", oldID, nil); err == nil {
		t.Fatal("retention kept the older terminal run")
	}
	var orphans int
	if err := r.store.Reader.QueryRowContext(ctx, "SELECT count(*) FROM api_automation_run_steps WHERE run_id=?", oldID).Scan(&orphans); err != nil || orphans != 0 {
		t.Fatalf("older terminal run left %d step rows: %v", orphans, err)
	}
}
