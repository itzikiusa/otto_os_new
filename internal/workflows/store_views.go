package workflows

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"otto/internal/chronotime"
	"otto/internal/core"
)

type RunHead struct {
	ID, WorkflowID, WorkspaceID, Status string
	Error                               *string
	NodeCount                           *uint32
	WorkflowName                        *string
}

func (s *Store) RunHead(ctx context.Context, id string, withNodeCount bool) (*RunHead, error) {
	count := "NULL"
	if withNodeCount {
		count = "json_array_length(r.nodes_json)"
	}
	var v RunHead
	var n *int64
	e := s.db.Reader.QueryRowContext(ctx, "SELECT r.id,r.workflow_id,r.workspace_id,r.status,r.error,"+count+",w.name FROM workflow_runs r LEFT JOIN workflows w ON w.id=r.workflow_id WHERE r.id=?", id).Scan(&v.ID, &v.WorkflowID, &v.WorkspaceID, &v.Status, &v.Error, &n, &v.WorkflowName)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	if n != nil {
		x := uint32(max(0, *n))
		v.NodeCount = &x
	}
	return &v, nil
}
func (s *Store) ListActiveRuns(ctx context.Context, workspace string) ([]ActiveWorkflowRun, error) {
	rows, e := s.db.Reader.QueryContext(ctx, `SELECT r.id,r.workflow_id,r.workspace_id,r.status,r.started_at,COALESCE(r.progress_json,r.nodes_json),r.waiting_approval,w.name,r.rev,r.hold_json,r.overview_json
		FROM workflow_runs r JOIN workflows w ON w.id=r.workflow_id
		WHERE r.workspace_id=? AND (r.status IN ('pending','running')
			OR (r.status='canceled' AND CASE WHEN json_valid(r.hold_json) THEN json_extract(r.hold_json,'$.kind')='paused' ELSE 0 END))
		ORDER BY r.started_at DESC`, workspace)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []ActiveWorkflowRun{}
	for rows.Next() {
		var v ActiveWorkflowRun
		var raw, started, status string
		var rev int64
		var hold, overview *string
		if e = rows.Scan(&v.RunID, &v.WorkflowID, &v.WorkspaceID, &status, &started, &raw, &v.WaitingApproval, &v.WorkflowName, &rev, &hold, &overview); e != nil {
			return nil, e
		}
		if e = json.Unmarshal([]byte(`"`+status+`"`), &v.Status); e != nil {
			return nil, e
		}
		v.StartedAt, e = chronotime.ParseRFC3339(started)
		if e != nil {
			return nil, e
		}
		count := countRunSteps(raw)
		v.NodesTotal, v.NodesDone = count.total, count.done
		v.Overview = pausedOverview(rev, pausedHold(v.Status, hold), count, historyOverview(overview, rev))
		out = append(out, v)
	}
	return out, rows.Err()
}
func versionBound(before *int64) int64 {
	if before == nil {
		return math.MaxInt64
	}
	return *before
}
func (s *Store) VersionSummaries(ctx context.Context, id string, before *int64, limit int64) ([]WorkflowVersionSummary, error) {
	rows, e := s.db.Reader.QueryContext(ctx, "SELECT id,workflow_id,version,note,created_by,created_at FROM workflow_versions WHERE workflow_id=? AND version<? ORDER BY version DESC LIMIT ?", id, versionBound(before), max(1, min(100, limit)))
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []WorkflowVersionSummary{}
	for rows.Next() {
		var v WorkflowVersionSummary
		var created string
		if e = rows.Scan(&v.ID, &v.WorkflowID, &v.Version, &v.Note, &v.CreatedBy, &created); e != nil {
			return nil, e
		}
		v.CreatedAt, e = chronotime.ParseRFC3339(created)
		if e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (s *Store) VersionPage(ctx context.Context, id string, before *int64, limit int64) ([]WorkflowVersion, error) {
	rows, e := s.db.Reader.QueryContext(ctx, "SELECT "+versionColumns+" FROM workflow_versions WHERE workflow_id=? AND version<? ORDER BY version DESC LIMIT ?", id, versionBound(before), max(1, min(100, limit)))
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []WorkflowVersion{}
	for rows.Next() {
		v, e := scanVersion(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (s *Store) CurrentVersion(ctx context.Context, id string) (version int64, e error) {
	e = s.db.Reader.QueryRowContext(ctx, "SELECT version FROM workflows WHERE id=?", id).Scan(&version)
	return version, dbError("current version", e)
}
func (s *Store) SnapshotVersion(ctx context.Context, v WorkflowVersion) error {
	graph, e := wire(v.Graph)
	if e != nil {
		return e
	}
	return s.exec(ctx, "snapshot version", `INSERT INTO workflow_versions(id,workflow_id,version,name,description,instructions,graph_json,note,on_restart,created_by,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?)`, core.NewID(), v.WorkflowID, v.Version, v.Name, v.Description, v.Instructions, graph, v.Note, v.OnRestart, v.CreatedBy, chronotime.Now().RFC3339())
}
