package swarmrepo

import (
	"context"
	"database/sql"
	"otto/internal/chronotime"
	"strings"
)

func (r *Repository) PendingTaskResults(ctx context.Context, id string) ([]SwarmRun, error) {
	return queryRows(ctx, r.store.Reader, "pending task results", replaceRunStar(pendingResultsSQL), scanRun, id)
}
func replaceRunStar(query string) string {
	return strings.ReplaceAll(query, "r.*", prefixedColumns("r", runColumns))
}
func (r *Repository) FinishTaskRouting(ctx context.Context, id string) error {
	_, e := r.exec(ctx, "finish task routing", `UPDATE swarm_runs SET result_json=json_set(result_json,'$._routing_complete',1) WHERE id=? AND status='done' AND json_valid(result_json)`, id)
	return e
}
func (r *Repository) StopVerificationRuns(ctx context.Context, id string) error {
	_, e := r.exec(ctx, "stop task verification runs", `UPDATE swarm_runs SET status='stopped',finished_at=?,error='task changed' WHERE task_id=? AND kind IN('verify','fix') AND status IN('queued','running','waiting')`, chronotime.Now().RFC3339(), id)
	return e
}
func (r *Repository) FailRunning(ctx context.Context, reason string) (uint64, error) {
	now := chronotime.Now().RFC3339()
	var stopped int64
	e := r.transaction(ctx, "begin swarm recovery", "commit swarm recovery", func(tx *sql.Tx) error {
		if _, e := txExec(ctx, tx, "refund interrupted swarm attempts", refundInterruptedSQL, now); e != nil {
			return e
		}
		var e error
		stopped, e = txExec(ctx, tx, "fail running swarm runs", stopInterruptedSQL, reason, now)
		return e
	})
	if e != nil {
		return 0, e
	}
	_, e = r.exec(ctx, "reset stranded swarm tasks", resetStrandedSQL, now)
	return uint64(stopped), e
}
func (r *Repository) stopActive(ctx context.Context, id string, reason *string, project bool) ([]string, error) {
	column := "swarm_id"
	selectLabel, updateLabel := "select active runs", "stop active runs"
	if project {
		column = "project_id"
		selectLabel = "select active project runs"
		updateLabel = "stop active project runs"
	}
	predicate := column + "=? AND status IN('queued','running','waiting')"
	ids, e := queryRows(ctx, r.store.Reader, selectLabel, "SELECT id FROM swarm_runs WHERE "+predicate, scanString, id)
	if e != nil {
		return nil, e
	}
	q := "UPDATE swarm_runs SET status='stopped',finished_at=?"
	args := []any{chronotime.Now().RFC3339()}
	if reason != nil {
		q += ",error=?"
		args = append(args, *reason)
	}
	args = append(args, id)
	_, e = r.exec(ctx, updateLabel, q+" WHERE "+predicate, args...)
	return ids, e
}
func (r *Repository) StopActiveRuns(ctx context.Context, id string) ([]string, error) {
	return r.stopActive(ctx, id, nil, false)
}
func (r *Repository) StopActiveRunsWithReason(ctx context.Context, id, reason string) ([]string, error) {
	return r.stopActive(ctx, id, &reason, false)
}
func (r *Repository) StopActiveRunsForProject(ctx context.Context, id string) ([]string, error) {
	return r.stopActive(ctx, id, nil, true)
}
