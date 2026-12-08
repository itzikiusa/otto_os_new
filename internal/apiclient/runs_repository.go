package apiclient

import (
	"context"
	"database/sql"
	"encoding/json"
	"otto/internal/chronotime"
)

func runHeader(run AutomationRun) AutomationRun {
	run.Report.Steps = []RunStepResult{}
	run.ResultRows = []uint64{}
	run.ResultIDs = []string{}
	run.StepsTotal = nil
	run.StepsPassed = nil
	return run
}
func (r *Repository) SaveRunHeader(ctx context.Context, run AutomationRun) error {
	total, passed := len(run.Report.Steps), 0
	for _, step := range run.Report.Steps {
		if step.OK {
			passed++
		}
	}
	header := runHeader(run)
	return r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, `INSERT INTO api_automation_runs(id,workspace_id,automation_id,status,created_at,finished_at,record_json,steps_total,steps_passed,steps_in_table) VALUES(?,?,?,?,?,?,?,?,?,1) ON CONFLICT(id) DO UPDATE SET status=excluded.status,finished_at=excluded.finished_at,record_json=excluded.record_json,steps_total=excluded.steps_total,steps_passed=excluded.steps_passed,steps_in_table=1`, run.ID, run.WorkspaceID, run.AutomationID, run.Status, run.CreatedAt, run.FinishedAt, jsonText(header), total, passed)
		return e
	})
}
func (r *Repository) AppendRunStep(ctx context.Context, wid, id string, idx, row uint64, stepID string, step RunStepResult) error {
	return r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		var found string
		if e := tx.QueryRowContext(ctx, "SELECT id FROM api_automation_runs WHERE workspace_id=? AND id=?", wid, id).Scan(&found); e != nil {
			return repoError("api automation run", e)
		}
		if _, e := tx.ExecContext(ctx, "INSERT INTO api_automation_run_steps(run_id,idx,dataset_row,step_result_id,result_json) VALUES(?,?,?,?,?)", id, int64(idx), int64(row), stepID, jsonText(step)); e != nil {
			return e
		}
		increment := 0
		if step.OK {
			increment = 1
		}
		_, e := tx.ExecContext(ctx, "UPDATE api_automation_runs SET steps_total=steps_total+1,steps_passed=steps_passed+?,steps_in_table=1 WHERE id=?", increment, id)
		return e
	})
}
func (r *Repository) GetRun(ctx context.Context, wid, id string, after *uint64) (AutomationRun, error) {
	var raw string
	var inTable bool
	if e := r.store.Reader.QueryRowContext(ctx, "SELECT record_json,steps_in_table FROM api_automation_runs WHERE workspace_id=? AND id=?", wid, id).Scan(&raw, &inTable); e != nil {
		return AutomationRun{}, repoError("api automation run", e)
	}
	var run AutomationRun
	if e := json.Unmarshal([]byte(raw), &run); e != nil {
		return run, e
	}
	offset := uint64(0)
	if after != nil {
		offset = *after
		run.Snapshot = nil
	}
	run.StepsTotal = nil
	run.StepsPassed = nil
	if !inTable {
		skip := func(n int) int {
			if offset >= uint64(n) {
				return n
			}
			return int(offset)
		}
		run.Report.Steps = run.Report.Steps[skip(len(run.Report.Steps)):]
		run.ResultRows = run.ResultRows[skip(len(run.ResultRows)):]
		run.ResultIDs = run.ResultIDs[skip(len(run.ResultIDs)):]
		return run, nil
	}
	rows, e := r.store.Reader.QueryContext(ctx, "SELECT dataset_row,step_result_id,result_json FROM api_automation_run_steps WHERE run_id=? AND idx>=? ORDER BY idx", id, int64(offset))
	if e != nil {
		return run, e
	}
	defer rows.Close()
	run.Report.Steps = []RunStepResult{}
	run.ResultRows = []uint64{}
	run.ResultIDs = []string{}
	for rows.Next() {
		var dataset int64
		var stepID, stepRaw string
		if e := rows.Scan(&dataset, &stepID, &stepRaw); e != nil {
			return run, e
		}
		var step RunStepResult
		if e := json.Unmarshal([]byte(stepRaw), &step); e != nil {
			return run, e
		}
		run.Report.Steps = append(run.Report.Steps, step)
		run.ResultRows = append(run.ResultRows, uint64(dataset))
		run.ResultIDs = append(run.ResultIDs, stepID)
	}
	return run, rows.Err()
}
func (r *Repository) ListRuns(ctx context.Context, wid string, automation, before *string) ([]AutomationRun, error) {
	rows, e := r.store.Reader.QueryContext(ctx, "SELECT record_json,steps_total,steps_passed,steps_in_table FROM api_automation_runs WHERE workspace_id=? AND (? IS NULL OR automation_id=?) AND (? IS NULL OR id<?) ORDER BY id DESC LIMIT 50", wid, automation, automation, before, before)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []AutomationRun{}
	for rows.Next() {
		var raw string
		var total, passed uint64
		var inTable bool
		if e := rows.Scan(&raw, &total, &passed, &inTable); e != nil {
			return nil, e
		}
		var run AutomationRun
		if e := json.Unmarshal([]byte(raw), &run); e != nil {
			return nil, e
		}
		if !inTable {
			total = uint64(len(run.Report.Steps))
			passed = 0
			for _, step := range run.Report.Steps {
				if step.OK {
					passed++
				}
			}
		}
		run = runHeader(run)
		run.Snapshot = nil
		run.StepsTotal = &total
		run.StepsPassed = &passed
		out = append(out, run)
	}
	return out, rows.Err()
}

// RecoverInterruptedRuns is an explicit owned-daemon boot action. It does not
// replay requests or start any scheduler; callers choose when to invoke it.
func (r *Repository) RecoverInterruptedRuns(ctx context.Context) error {
	return r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		rows, e := tx.QueryContext(ctx, "SELECT id,record_json FROM api_automation_runs WHERE status='running'")
		if e != nil {
			return e
		}
		type pending struct {
			id  string
			run AutomationRun
		}
		all := []pending{}
		for rows.Next() {
			var id, raw string
			if e := rows.Scan(&id, &raw); e != nil {
				rows.Close()
				return e
			}
			var run AutomationRun
			if e := json.Unmarshal([]byte(raw), &run); e != nil {
				rows.Close()
				return e
			}
			all = append(all, pending{id, run})
		}
		if e := rows.Err(); e != nil {
			rows.Close()
			return e
		}
		rows.Close()
		for _, entry := range all {
			run := entry.run
			now := chronotime.Now().RFC3339()
			message := "Daemon stopped during this run; completed steps are retained. Requests are not replayed automatically."
			run.Status = "interrupted"
			run.FinishedAt = &now
			run.Error = &message
			if _, e := tx.ExecContext(ctx, "UPDATE api_automation_runs SET status=?,finished_at=?,record_json=? WHERE id=?", run.Status, now, jsonText(run), entry.id); e != nil {
				return e
			}
		}
		return nil
	})
}
