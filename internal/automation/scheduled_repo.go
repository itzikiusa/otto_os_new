package automation

import (
	"context"
	"database/sql"
	"encoding/json"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/serdejson"
	"otto/internal/state"
	"sort"
)

type ScheduledTasksRepo struct {
	store  *state.Store
	reader queryer
}

func NewScheduledTasksRepo(s *state.Store) *ScheduledTasksRepo {
	return &ScheduledTasksRepo{store: s, reader: s.Reader}
}

const taskColumns = `id,workspace_id,name,kind,prompt,skill,provider,model,cwd,schedule_json,destination_json,enabled,timezone,workflow_id,sandbox,max_retries,notify_on_change,attach_proof,schedule_generation,admission_generation,last_run_at,last_status,next_run_at,armed_at,created_by,created_at,updated_at`
const runColumns = `id,task_id,workspace_id,status,trigger,started_at,finished_at,summary,report_path,report_rel,delivered,delivery_error,error,session_id,report_hash,proof_pack_id,attempts,skipped_delivery,workflow_run_id,created_at`

func scanTask(row scanner) (v ScheduledTask, e error) {
	var schedule, destination string
	var enabled, notify, proof int64
	e = row.Scan(&v.ID, &v.WorkspaceID, &v.Name, &v.Kind, &v.Prompt, &v.Skill, &v.Provider, &v.Model, &v.CWD, &schedule, &destination, &enabled, &v.Timezone, &v.WorkflowID, &v.Sandbox, &v.MaxRetries, &notify, &proof, &v.ScheduleGeneration, &v.AdmissionGeneration, &v.LastRunAt, &v.LastStatus, &v.NextRunAt, &v.ArmedAt, &v.CreatedBy, &v.CreatedAt, &v.UpdatedAt)
	if e == nil {
		v.Enabled = enabled != 0
		v.NotifyOnChange = notify != 0
		v.AttachProof = proof != 0
		v.Schedule = fallbackValue(schedule)
		v.Destination = fallbackValue(destination)
	}
	return
}
func scanRun(row scanner) (v ScheduledTaskRun, e error) {
	var delivered, skipped int64
	e = row.Scan(&v.ID, &v.TaskID, &v.WorkspaceID, &v.Status, &v.Trigger, &v.StartedAt, &v.FinishedAt, &v.Summary, &v.ReportPath, &v.ReportRel, &delivered, &v.DeliveryError, &v.Error, &v.SessionID, &v.ReportHash, &v.ProofPackID, &v.Attempts, &skipped, &v.WorkflowRunID, &v.CreatedAt)
	v.Delivered = delivered != 0
	v.SkippedDelivery = skipped != 0
	return
}
func (r *ScheduledTasksRepo) Create(ctx context.Context, n NewScheduledTask) (ScheduledTask, error) {
	id, now := core.NewID(), chronotime.Now().RFC3339()
	schedule, e := valueWire(n.Schedule)
	if e != nil {
		return ScheduledTask{}, internal("serialize schedule: " + e.Error())
	}
	destination, e := valueWire(n.Destination)
	if e != nil {
		return ScheduledTask{}, internal("serialize destination: " + e.Error())
	}
	_, e = r.store.Writer.ExecContext(ctx, `INSERT INTO scheduled_tasks(id,workspace_id,name,kind,prompt,skill,provider,model,cwd,schedule_json,destination_json,enabled,timezone,workflow_id,sandbox,max_retries,notify_on_change,attach_proof,created_by,created_at,updated_at,armed_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, n.WorkspaceID, n.Name, n.Kind, n.Prompt, n.Skill, n.Provider, n.Model, n.CWD, schedule, destination, n.Enabled, n.Timezone, n.WorkflowID, n.Sandbox, n.MaxRetries, n.NotifyOnChange, n.AttachProof, n.CreatedBy, now, now, now)
	if e != nil {
		return ScheduledTask{}, dbError("create scheduled task", e)
	}
	return r.Get(ctx, id)
}
func (r *ScheduledTasksRepo) Get(ctx context.Context, id string) (ScheduledTask, error) {
	v, e := scanTask(r.reader.QueryRowContext(ctx, `SELECT `+taskColumns+` FROM scheduled_tasks WHERE id=?`, id))
	return v, dbError("scheduled task not found", e)
}
func (r *ScheduledTasksRepo) tasks(ctx context.Context, label, q string, args ...any) ([]ScheduledTask, error) {
	rows, e := r.reader.QueryContext(ctx, q, args...)
	if e != nil {
		return nil, dbError(label, e)
	}
	defer rows.Close()
	out := []ScheduledTask{}
	for rows.Next() {
		v, e := scanTask(rows)
		if e != nil {
			return nil, dbError(label, e)
		}
		out = append(out, v)
	}
	return out, dbError(label, rows.Err())
}
func (r *ScheduledTasksRepo) ListByWorkspace(ctx context.Context, ws string) ([]ScheduledTask, error) {
	return r.tasks(ctx, "list scheduled tasks", `SELECT `+taskColumns+` FROM scheduled_tasks WHERE workspace_id=? ORDER BY created_at DESC`, ws)
}
func (r *ScheduledTasksRepo) ListEnabled(ctx context.Context) ([]ScheduledTask, error) {
	return r.tasks(ctx, "list enabled scheduled tasks", `SELECT `+taskColumns+` FROM scheduled_tasks WHERE enabled=1 AND EXISTS(SELECT 1 FROM workspaces w WHERE w.id=scheduled_tasks.workspace_id AND w.archived=0)`)
}
func (r *ScheduledTasksRepo) Update(ctx context.Context, id string, p ScheduledTaskPatch) (ScheduledTask, error) {
	return r.UpdateWithNextRun(ctx, id, p, func(ScheduledTask) *string { return nil })
}
func (r *ScheduledTasksRepo) UpdateWithNextRun(ctx context.Context, id string, p ScheduledTaskPatch, nextRun func(ScheduledTask) *string) (result ScheduledTask, e error) {
	e = withWrite(ctx, r.store, "begin scheduled task edit", "commit scheduled task edit", func(tx *sql.Tx) error {
		current, e := scanTask(tx.QueryRowContext(ctx, `SELECT `+taskColumns+` FROM scheduled_tasks WHERE id=?`, id))
		if e != nil {
			return dbError("scheduled task for edit", e)
		}
		timing := p.Schedule != nil && !equalJSON(*p.Schedule, current.Schedule) || p.Timezone != nil && *p.Timezone != current.Timezone
		enabled := current.Enabled
		if p.Enabled != nil {
			enabled = *p.Enabled
		}
		rearm := timing || !current.Enabled && enabled
		admission := timing || enabled != current.Enabled
		spec := current.Schedule
		if p.Schedule != nil {
			spec = *p.Schedule
		}
		var scheduleFields map[string]json.RawMessage
		_ = json.Unmarshal(spec, &scheduleFields)
		var cadence string
		_ = json.Unmarshal(scheduleFields["cadence"], &cadence)
		reset := timing && cadence == "once"
		var schedule, destination *string
		if p.Schedule != nil {
			v, e := valueWire(*p.Schedule)
			if e != nil {
				return internal("serialize schedule: " + e.Error())
			}
			schedule = &v
		}
		if p.Destination != nil {
			v, e := valueWire(*p.Destination)
			if e != nil {
				return internal("serialize destination: " + e.Error())
			}
			destination = &v
		}
		var skill, workflow *string
		if p.Skill != nil {
			skill = *p.Skill
		}
		if p.WorkflowID != nil {
			workflow = *p.WorkflowID
		}
		now := chronotime.Now().RFC3339()
		_, e = tx.ExecContext(ctx, `UPDATE scheduled_tasks SET name=COALESCE(?,name),prompt=COALESCE(?,prompt),skill=CASE WHEN ? THEN ? ELSE skill END,provider=COALESCE(?,provider),model=COALESCE(?,model),cwd=COALESCE(?,cwd),schedule_json=COALESCE(?,schedule_json),destination_json=COALESCE(?,destination_json),enabled=COALESCE(?,enabled),timezone=COALESCE(?,timezone),workflow_id=CASE WHEN ? THEN ? ELSE workflow_id END,sandbox=COALESCE(?,sandbox),max_retries=COALESCE(?,max_retries),notify_on_change=COALESCE(?,notify_on_change),attach_proof=COALESCE(?,attach_proof),updated_at=? WHERE id=?`, p.Name, p.Prompt, p.Skill != nil, skill, p.Provider, p.Model, p.CWD, schedule, destination, p.Enabled, p.Timezone, p.WorkflowID != nil, workflow, p.Sandbox, p.MaxRetries, p.NotifyOnChange, p.AttachProof, now, id)
		if e != nil {
			return dbError("update scheduled task", e)
		}
		updated, e := scanTask(tx.QueryRowContext(ctx, `SELECT `+taskColumns+` FROM scheduled_tasks WHERE id=?`, id))
		if e != nil {
			return dbError("updated scheduled task", e)
		}
		next := updated.NextRunAt
		if rearm {
			next = nextRun(updated)
		}
		result, e = scanTask(tx.QueryRowContext(ctx, `UPDATE scheduled_tasks SET schedule_generation=schedule_generation+?,admission_generation=admission_generation+?,armed_at=CASE WHEN ? THEN ? ELSE armed_at END,last_run_at=CASE WHEN ? THEN NULL ELSE last_run_at END,next_run_at=? WHERE id=? RETURNING `+taskColumns, boolInt(timing), boolInt(admission), rearm, now, reset, next, id))
		return dbError("rearm edited scheduled task", e)
	})
	return result, dbError("scheduled task edit", e)
}
func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
func (r *ScheduledTasksRepo) SettleGeneration(ctx context.Context, id string, generation int64, last *string, status string, next *string) (bool, error) {
	res, e := r.store.Writer.ExecContext(ctx, `UPDATE scheduled_tasks SET last_run_at=COALESCE(?,last_run_at),last_status=?,next_run_at=?,updated_at=? WHERE id=? AND schedule_generation=?`, last, status, next, chronotime.Now().RFC3339(), id, generation)
	if e != nil {
		return false, dbError("settle scheduled occurrence", e)
	}
	n, e := res.RowsAffected()
	return n > 0, e
}
func (r *ScheduledTasksRepo) SetLastStatus(ctx context.Context, id, status string) error {
	_, e := r.store.Writer.ExecContext(ctx, `UPDATE scheduled_tasks SET last_status=?,updated_at=? WHERE id=?`, status, chronotime.Now().RFC3339(), id)
	return dbError("set scheduled task last status", e)
}
func (r *ScheduledTasksRepo) Delete(ctx context.Context, id string) error {
	_, e := r.store.Writer.ExecContext(ctx, `DELETE FROM scheduled_tasks WHERE id=?`, id)
	return dbError("delete scheduled task", e)
}

type admittedTaskSnapshot struct {
	Version             uint8         `json:"version"`
	ScheduleGeneration  int64         `json:"schedule_generation"`
	AdmissionGeneration int64         `json:"admission_generation"`
	Task                ScheduledTask `json:"task"`
}

func snapshotSchema() serdejson.Schema {
	s := scheduledTaskSchema()
	return serdejson.Schema{Name: "AdmittedTaskSnapshot", Fields: []serdejson.Field{{Name: "version", Kind: serdejson.Uint8, Required: true}, {Name: "schedule_generation", Kind: serdejson.Int64, Required: true}, {Name: "admission_generation", Kind: serdejson.Int64, Required: true}, {Name: "task", Kind: serdejson.Struct, Schema: &s, Required: true}}}
}
func decodeSnapshot(raw string) (s admittedTaskSnapshot, e error) {
	e = decodeTyped([]byte(raw), snapshotSchema(), &s)
	return
}
func (r *ScheduledTasksRepo) AdmitRun(ctx context.Context, captured ScheduledTask, trigger string) (run ScheduledTaskRun, e error) {
	raw, e := json.Marshal(admittedTaskSnapshot{1, captured.ScheduleGeneration, captured.AdmissionGeneration, captured})
	if e != nil {
		return run, internal("encode admission snapshot: " + e.Error())
	}
	e = withWrite(ctx, r.store, "begin scheduled task admission", "commit scheduled task admission", func(tx *sql.Tx) error {
		res, e := tx.ExecContext(ctx, `UPDATE scheduled_tasks SET admission_generation=admission_generation+1 WHERE id=? AND workspace_id=? AND EXISTS(SELECT 1 FROM workspaces w WHERE w.id=scheduled_tasks.workspace_id AND w.archived=0) AND (? != 'schedule' OR (enabled=1 AND admission_generation=? AND schedule_generation=? AND last_run_at IS ?)) AND NOT EXISTS(SELECT 1 FROM scheduled_task_runs WHERE task_id=scheduled_tasks.id AND status='running')`, captured.ID, captured.WorkspaceID, trigger, captured.AdmissionGeneration, captured.ScheduleGeneration, captured.LastRunAt)
		if e != nil {
			return dbError("claim scheduled task admission", e)
		}
		n, e := res.RowsAffected()
		if e != nil {
			return e
		}
		if n == 0 {
			var archived int64
			if tx.QueryRowContext(ctx, `SELECT archived FROM workspaces WHERE id=?`, captured.WorkspaceID).Scan(&archived) == nil && archived != 0 {
				return core.Error{Kind: core.Conflict, Detail: "workspace is archived"}
			}
			return core.Error{Kind: core.Conflict, Detail: "task dispatch is no longer eligible or a run is already in progress"}
		}
		id, now := core.NewID(), chronotime.Now().RFC3339()
		run, e = scanRun(tx.QueryRowContext(ctx, `INSERT INTO scheduled_task_runs(id,task_id,workspace_id,status,trigger,started_at,summary,delivered,created_at,admitted_task_json) VALUES(?,?,?,'running',?,?,'',0,?,?) RETURNING `+runColumns, id, captured.ID, captured.WorkspaceID, trigger, now, now, string(raw)))
		return dbError("insert admitted scheduled run", e)
	})
	return run, dbError("scheduled task admission", e)
}
func (r *ScheduledTasksRepo) GetRunTaskSnapshot(ctx context.Context, id string) (ScheduledTask, error) {
	var taskID, ws string
	var raw *string
	e := r.reader.QueryRowContext(ctx, `SELECT task_id,workspace_id,admitted_task_json FROM scheduled_task_runs WHERE id=?`, id).Scan(&taskID, &ws, &raw)
	if e != nil {
		return ScheduledTask{}, dbError("read admission snapshot", e)
	}
	if raw == nil {
		return ScheduledTask{}, internal("admission snapshot is unavailable for this legacy run")
	}
	s, e := decodeSnapshot(*raw)
	if e != nil {
		return ScheduledTask{}, internal("admission snapshot is malformed")
	}
	if s.Version != 1 || s.ScheduleGeneration < 0 || s.AdmissionGeneration < 0 || s.Task.ID != taskID || s.Task.WorkspaceID != ws {
		return ScheduledTask{}, internal("admission snapshot has an unsupported version or invalid ownership")
	}
	s.Task.ScheduleGeneration = s.ScheduleGeneration
	s.Task.AdmissionGeneration = s.AdmissionGeneration
	return s.Task, nil
}
func (r *ScheduledTasksRepo) GetRunTaskForRecovery(ctx context.Context, id string) (ScheduledTask, error) {
	var taskID, started string
	var legacy bool
	e := r.reader.QueryRowContext(ctx, `SELECT task_id,started_at,admitted_task_json IS NULL FROM scheduled_task_runs WHERE id=?`, id).Scan(&taskID, &started, &legacy)
	if e != nil {
		return ScheduledTask{}, dbError("read admission snapshot", e)
	}
	if !legacy {
		return r.GetRunTaskSnapshot(ctx, id)
	}
	task, e := r.Get(ctx, taskID)
	if e != nil {
		return task, e
	}
	updated, ue := chronotime.ParseRFC3339(task.UpdatedAt)
	begin, be := chronotime.ParseRFC3339(started)
	if ue == nil && be == nil && updated.Compare(begin) <= 0 {
		return task, nil
	}
	return ScheduledTask{}, internal("this run predates admission snapshots and its task changed since it started")
}
func (r *ScheduledTasksRepo) CreateRun(ctx context.Context, n NewRun) (ScheduledTaskRun, error) {
	id, now := core.NewID(), chronotime.Now().RFC3339()
	_, e := r.store.Writer.ExecContext(ctx, `INSERT INTO scheduled_task_runs(id,task_id,workspace_id,status,trigger,started_at,summary,delivered,created_at) VALUES(?,?,?,'running',?,?,'',0,?)`, id, n.TaskID, n.WorkspaceID, n.Trigger, now, now)
	if e != nil {
		return ScheduledTaskRun{}, dbError("create scheduled task run", e)
	}
	return r.GetRun(ctx, id)
}
func (r *ScheduledTasksRepo) FinishRunIfRunning(ctx context.Context, id string, f FinishRun) (bool, error) {
	res, e := r.store.Writer.ExecContext(ctx, `UPDATE scheduled_task_runs SET status=?,summary=?,report_path=?,report_rel=?,delivered=?,delivery_error=?,error=?,session_id=COALESCE(?,session_id),report_hash=?,proof_pack_id=?,attempts=?,skipped_delivery=?,workflow_run_id=COALESCE(?,workflow_run_id),finished_at=? WHERE id=? AND status='running'`, f.Status, f.Summary, f.ReportPath, f.ReportRel, f.Delivered, f.DeliveryError, f.Error, f.SessionID, f.ReportHash, f.ProofPackID, max(f.Attempts, 1), f.SkippedDelivery, f.WorkflowRunID, chronotime.Now().RFC3339(), id)
	if e != nil {
		return false, dbError("finish scheduled task run", e)
	}
	n, e := res.RowsAffected()
	return n == 1, dbError("finish scheduled task run", e)
}

// FinishCanceledRun attaches final stop metadata (error, session/workflow IDs,
// attempts) to a run either still running or freshly fenced to 'canceled' by
// CancelHandoff (error IS NULL). It never overwrites non-canceled terminal
// states or an already-finalized canceled row.
func (r *ScheduledTasksRepo) FinishCanceledRun(ctx context.Context, id string, f FinishRun) (bool, error) {
	res, e := r.store.Writer.ExecContext(ctx, `UPDATE scheduled_task_runs SET status='canceled',summary=?,report_path=?,report_rel=?,delivered=?,delivery_error=?,error=?,session_id=COALESCE(?,session_id),report_hash=?,proof_pack_id=?,attempts=?,skipped_delivery=?,workflow_run_id=COALESCE(?,workflow_run_id),finished_at=COALESCE(finished_at,?) WHERE id=? AND (status='running' OR (status='canceled' AND error IS NULL))`, f.Summary, f.ReportPath, f.ReportRel, f.Delivered, f.DeliveryError, f.Error, f.SessionID, f.ReportHash, f.ProofPackID, max(f.Attempts, 1), f.SkippedDelivery, f.WorkflowRunID, chronotime.Now().RFC3339(), id)
	if e != nil {
		return false, dbError("finish canceled scheduled task run", e)
	}
	n, e := res.RowsAffected()
	return n == 1, dbError("finish canceled scheduled task run", e)
}
func (r *ScheduledTasksRepo) FinishRun(ctx context.Context, id string, f FinishRun) error {
	_, e := r.FinishRunIfRunning(ctx, id, f)
	return e
}
func (r *ScheduledTasksRepo) SetRunSession(ctx context.Context, id, session string) error {
	_, e := r.store.Writer.ExecContext(ctx, `UPDATE scheduled_task_runs SET session_id=? WHERE id=?`, session, id)
	return dbError("set run session", e)
}
func (r *ScheduledTasksRepo) SetRunWorkflowRun(ctx context.Context, id, child string) error {
	_, e := r.store.Writer.ExecContext(ctx, `UPDATE scheduled_task_runs SET workflow_run_id=? WHERE id=?`, child, id)
	return dbError("set run workflow run", e)
}
func (r *ScheduledTasksRepo) GetRun(ctx context.Context, id string) (ScheduledTaskRun, error) {
	v, e := scanRun(r.reader.QueryRowContext(ctx, `SELECT `+runColumns+` FROM scheduled_task_runs WHERE id=?`, id))
	return v, dbError("scheduled task run not found", e)
}
func (r *ScheduledTasksRepo) runs(ctx context.Context, label, q string, args ...any) ([]ScheduledTaskRun, error) {
	rows, e := r.reader.QueryContext(ctx, q, args...)
	if e != nil {
		return nil, dbError(label, e)
	}
	defer rows.Close()
	out := []ScheduledTaskRun{}
	for rows.Next() {
		v, e := scanRun(rows)
		if e != nil {
			return nil, dbError(label, e)
		}
		out = append(out, v)
	}
	return out, dbError(label, rows.Err())
}
func (r *ScheduledTasksRepo) ListRuns(ctx context.Context, id string, limit int64) ([]ScheduledTaskRun, error) {
	return r.runs(ctx, "list scheduled task runs", `SELECT `+runColumns+` FROM scheduled_task_runs WHERE task_id=? ORDER BY started_at DESC LIMIT ?`, id, max(limit, 1))
}
func (r *ScheduledTasksRepo) ListRunningWorkflowHandoffs(ctx context.Context) ([]ScheduledTaskRun, error) {
	return r.runs(ctx, "list running workflow hand-offs", `SELECT `+runColumns+` FROM scheduled_task_runs WHERE status='running' AND workflow_run_id IS NOT NULL ORDER BY started_at`)
}
func (r *ScheduledTasksRepo) ReapRunning(ctx context.Context) (int64, error) {
	res, e := r.store.Writer.ExecContext(ctx, `UPDATE scheduled_task_runs SET status='error',error='interrupted by daemon restart',finished_at=? WHERE status='running' AND workflow_run_id IS NULL`, chronotime.Now().RFC3339())
	if e != nil {
		return 0, dbError("reap running scheduled task runs", e)
	}
	return res.RowsAffected()
}
func (r *ScheduledTasksRepo) LastOKReportHash(ctx context.Context, taskID, exclude string, destination json.RawMessage) (*string, error) {
	var hash, deliveryError, raw *string
	var delivered, skipped int64
	e := r.reader.QueryRowContext(ctx, `SELECT report_hash,delivery_error,delivered,skipped_delivery,admitted_task_json FROM scheduled_task_runs WHERE task_id=? AND status='ok' AND id!=? AND report_hash IS NOT NULL ORDER BY started_at DESC,id DESC LIMIT 1`, taskID, exclude).Scan(&hash, &deliveryError, &delivered, &skipped, &raw)
	if e == sql.ErrNoRows {
		return nil, nil
	}
	if e != nil {
		return nil, dbError("last ok report hash", e)
	}
	if !(delivered != 0 || skipped != 0) || raw == nil {
		return nil, nil
	}
	snapshot, e := decodeSnapshot(*raw)
	if e != nil || snapshot.Version != 1 || !equalJSON(snapshot.Task.Destination, destination) {
		return nil, nil
	}
	return hash, nil
}
func (r *ScheduledTasksRepo) PruneRuns(ctx context.Context, id string, keep int64) (paths []string, e error) {
	paths = []string{}
	e = withWrite(ctx, r.store, "begin scheduled run pruning", "commit scheduled run pruning", func(tx *sql.Tx) error {
		rows, e := tx.QueryContext(ctx, `DELETE FROM scheduled_task_runs WHERE id IN(SELECT id FROM scheduled_task_runs WHERE task_id=? ORDER BY started_at DESC,id DESC LIMIT -1 OFFSET ?) RETURNING report_path`, id, max(keep, 0))
		if e != nil {
			return dbError("prune scheduled task runs", e)
		}
		candidates := map[string]struct{}{}
		for rows.Next() {
			var path *string
			if e = rows.Scan(&path); e != nil {
				rows.Close()
				return e
			}
			if path != nil {
				candidates[*path] = struct{}{}
			}
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return e
		}
		sorted := []string{}
		for p := range candidates {
			sorted = append(sorted, p)
		}
		sort.Strings(sorted)
		for _, path := range sorted {
			var owned bool
			if e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM scheduled_task_runs WHERE report_path=?)`, path).Scan(&owned); e != nil {
				return dbError("check retained report ownership", e)
			}
			if !owned {
				paths = append(paths, path)
			}
		}
		return nil
	})
	return paths, dbError("scheduled run pruning", e)
}
