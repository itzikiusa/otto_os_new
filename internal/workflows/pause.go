package workflows

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"otto/internal/chronotime"
	"otto/internal/textutil"
)

// RunHold is the saved reason a driver stopped with unfinished work.
type RunHold struct {
	Kind      string          `json:"kind"`
	Reason    string          `json:"reason"`
	Since     chronotime.Time `json:"since"`
	By        *string         `json:"by,omitempty"`
	NodeIDs   []string        `json:"node_ids"`
	Iteration *uint32         `json:"iteration,omitempty"`
}

func pausedHold(status RunStatus, raw *string) *RunHold {
	if status != RunCanceled || raw == nil {
		return nil
	}
	var hold RunHold
	if json.Unmarshal([]byte(*raw), &hold) != nil || hold.Kind != "paused" {
		return nil
	}
	return &hold
}

type runStepCounts struct {
	done, total uint32
}

func countRunSteps(raw string) runStepCounts {
	var nodes []struct {
		Status NodeStatus `json:"status"`
	}
	if json.Unmarshal([]byte(raw), &nodes) != nil {
		return runStepCounts{}
	}
	count := runStepCounts{total: uint32(len(nodes))}
	for _, n := range nodes {
		if n.Status == NodeSuccess || n.Status == NodeSkipped {
			count.done++
		}
	}
	return count
}

func pausedOverview(rev int64, hold *RunHold, count runStepCounts, saved *runHistoryOverview) *runHistoryOverview {
	if hold == nil {
		return nil
	}
	v := ordinaryRunOverview(rev, "paused", hold.Reason, count)
	if saved != nil && saved.State == "paused" {
		v = *saved
	}
	raw := encodeRaw(hold)
	v.Hold = &raw
	return &v
}

func ordinaryRunOverview(rev int64, state, headline string, count runStepCounts) runHistoryOverview {
	return runHistoryOverview{
		State: state, Headline: headline, Rev: rev,
		StepsDone: count.done, StepsTotal: count.total,
		Attention: []json.RawMessage{}, Deliverables: []json.RawMessage{},
		Usage: json.RawMessage(`{"input_tokens":0,"output_tokens":0}`),
		Time:  json.RawMessage(`{"queued_ms":0,"waiting_ms":0,"with_you_ms":0,"working_ms":0}`),
	}
}

func savePausedOverview(ctx context.Context, tx *sql.Tx, id string, rev int64, hold *RunHold, nodes string) error {
	raw, e := wire(pausedOverview(rev, hold, countRunSteps(nodes), nil))
	if e != nil {
		return e
	}
	_, e = tx.ExecContext(ctx, "UPDATE workflow_runs SET overview_json=? WHERE id=? AND rev=?", raw, id, rev)
	return e
}

func (s *Store) requestPause(ctx context.Context, run WorkflowRun, hold RunHold) error {
	raw, e := wire(hold)
	if e != nil {
		return e
	}
	e = s.db.WithWrite(ctx, func(tx *sql.Tx) error {
		var rev int64
		var nodes string
		e := tx.QueryRowContext(ctx, `UPDATE workflow_runs SET status='canceled',error=?,
			finished_at=?,hold_json=?,waiting_approval=0,approval_node_id=NULL,attention=0,rev=rev+1
			WHERE id=? AND workspace_id=? AND status IN ('pending','running')
			RETURNING rev,COALESCE(progress_json,nodes_json)`, hold.Reason, hold.Since.RFC3339(), raw, run.ID, run.WorkspaceID).Scan(&rev, &nodes)
		if errors.Is(e, sql.ErrNoRows) {
			return conflict("the run is not running")
		}
		if e != nil {
			return e
		}
		return savePausedOverview(ctx, tx, run.ID, rev, &hold, nodes)
	})
	return dbError("pause workflow run", e)
}

func resetRunningNodes(nodes []NodeRunState) []string {
	var ids []string
	for i := range nodes {
		if nodes[i].Status == NodeRunning {
			ids = append(ids, nodes[i].NodeID)
			nodes[i].Status = NodePending
			nodes[i].Error = nil
			nodes[i].Activity = nil
		}
	}
	return ids
}

func (s *Service) settlePaused(ctx context.Context, run WorkflowRun) (bool, error) {
	saved, e := s.o.Store.GetRun(ctx, run.ID)
	if e != nil || saved.Hold == nil {
		return false, e
	}
	hold := *saved.Hold
	// A losing Stop must still see the original in-memory cancellation states.
	run.Nodes = cloneStates(run.Nodes)
	hold.NodeIDs = append(hold.NodeIDs, resetRunningNodes(run.Nodes)...)
	nodes, projection, e := s.o.Store.progressWrite(run.ID, run.Nodes)
	if e != nil {
		return true, e
	}
	raw, e := wire(hold)
	if e != nil {
		return true, e
	}
	var rev int64
	e = s.o.Store.db.WithWrite(ctx, func(tx *sql.Tx) error {
		e := tx.QueryRowContext(ctx, `UPDATE workflow_runs SET nodes_json=?,progress_json=?,hold_json=?,rev=rev+1
			WHERE id=? AND workspace_id=? AND status='canceled' AND hold_json=?
			RETURNING rev`, nodes, projection, raw, run.ID, run.WorkspaceID, saved.holdSnapshot).Scan(&rev)
		if e != nil {
			return e
		}
		return savePausedOverview(ctx, tx, run.ID, rev, &hold, projection)
	})
	if errors.Is(e, sql.ErrNoRows) {
		return false, nil
	}
	if e != nil {
		return true, dbError("settle paused run", e)
	}
	run.Status, run.Rev, run.WaitingApproval = RunCanceled, rev, false
	run.Hold = &hold
	run.Overview = pausedOverview(rev, &hold, countRunSteps(projection), nil)
	s.emit(run, nil)
	return true, nil
}

func (s *Service) Pause(ctx context.Context, run WorkflowRun, by, displayName string) (WorkflowRun, error) {
	ctx, done, e := s.beginAdmission(ctx)
	if e != nil {
		return WorkflowRun{}, e
	}
	defer done()
	hold := RunHold{
		Kind: "paused", Reason: textutil.PrefixChars("Paused by "+displayName, 300),
		Since: chronotime.Now(), By: &by, NodeIDs: []string{},
	}
	if e = s.o.Store.requestPause(ctx, run, hold); e != nil {
		return WorkflowRun{}, e
	}
	s.o.Store.AnnounceCancel(run.ID)
	out, e := s.o.Store.GetRun(ctx, run.ID)
	if e == nil {
		s.emit(out, nil)
	}
	return out, e
}

func (s *Store) preparePausedResume(ctx context.Context, run WorkflowRun, scope RunScope) (int64, error) {
	resetRunningNodes(run.Nodes)
	var unfinished []string
	for _, n := range run.Nodes {
		if n.Status == NodePending {
			unfinished = append(unfinished, n.NodeID)
		}
	}
	nodes, projection, e := s.progressWrite(run.ID, run.Nodes)
	if e != nil {
		return 0, e
	}
	raw, e := wire(scope)
	if e != nil {
		return 0, e
	}
	var rev int64
	e = s.db.WithWrite(ctx, func(tx *sql.Tx) error {
		e := tx.QueryRowContext(ctx, `UPDATE workflow_runs SET status='pending',finished_at=NULL,error=NULL,
			nodes_json=?,progress_json=?,resume_scope_json=?,hold_json=NULL,overview_json=NULL,
			attention=0,waiting_approval=0,approval_node_id=NULL,resume_attempts=0,rev=rev+1,
			checkpoint_generation=checkpoint_generation+1
			WHERE id=? AND workspace_id=? AND status='canceled' AND hold_json=? RETURNING rev`,
			nodes, projection, raw, run.ID, run.WorkspaceID, run.holdSnapshot).Scan(&rev)
		if errors.Is(e, sql.ErrNoRows) {
			return conflict("The held run changed. Reload it before resuming.")
		}
		if e != nil {
			return e
		}
		if len(unfinished) == 0 {
			return nil
		}
		return resetRunCheckpoints(ctx, tx, run.ID, unfinished, false)
	})
	return rev, dbError("resume paused run", e)
}

func (s *Service) ResumePaused(ctx context.Context, id string, extend *ResumeExtend) (WorkflowRun, error) {
	ctx, done, e := s.beginAdmission(ctx)
	if e != nil {
		return WorkflowRun{}, e
	}
	defer done()
	if s.DriverAlive(id) {
		return WorkflowRun{}, conflict("the run is still stopping — try again in a few seconds")
	}
	run, e := s.o.Store.GetRun(ctx, id)
	if e != nil {
		return run, e
	}
	if run.Hold == nil {
		return run, conflict("the run is not held")
	}
	wf, e := s.o.Store.DefinitionForRun(ctx, run)
	if e != nil {
		return run, e
	}
	if extend != nil && (extend.Iterations != nil || extend.ActiveS != nil) {
		for _, n := range wf.Graph.Nodes {
			if n.Kind == "loop" {
				for _, id := range run.Hold.NodeIDs {
					if n.ID == id {
						return run, conflict("extending a held loop is unavailable")
					}
				}
			}
		}
	}
	scope, e := s.o.Store.RunScope(ctx, run.ID)
	if e != nil {
		return run, e
	}
	scope.ContinueUnfinished = true
	rev, e := s.o.Store.preparePausedResume(ctx, run, scope)
	if e != nil {
		return run, e
	}
	run.Status, run.Rev, run.WaitingApproval, run.Hold = RunPending, rev, false, nil
	count := runStepCounts{total: uint32(len(run.Nodes))}
	for _, n := range run.Nodes {
		if n.Status == NodeSuccess || n.Status == NodeSkipped {
			count.done++
		}
	}
	overview := ordinaryRunOverview(rev, "queued", "Queued", count)
	run.Overview = &overview
	// Replace the sidebar's paused overview before a resumed driver publishes.
	s.emit(run, nil)
	s.enqueueCommittedRun(run.ID, nil)
	return s.o.Store.GetRun(ctx, run.ID)
}
