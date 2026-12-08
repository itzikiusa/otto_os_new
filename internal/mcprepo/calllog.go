package mcprepo

import (
	"context"
	"otto/internal/core"
	"otto/internal/mcp"
	"otto/internal/state"
)

type CallLog struct{ store *state.Store }

func NewCallLog(store *state.Store) *CallLog { return &CallLog{store: store} }

const callColumns = `id,workspace_id,server_id,server_name,tool,direction,caller_user_id,caller_kind,args_redacted_json,decision,decision_reason,risk_label,injection_risk,dry_run,ok,error,latency_ms,bytes,rows,approval_id,caller_session_id,created_at`

func readCall(row scanner) (mcp.CallLogRow, error) {
	var v mcp.CallLogRow
	var dry, ok int64
	err := row.Scan(&v.ID, &v.WorkspaceID, &v.ServerID, &v.ServerName, &v.Tool, &v.Direction, &v.CallerUserID, &v.CallerKind, &v.ArgsRedactedJSON, &v.Decision, &v.DecisionReason, &v.RiskLabel, &v.InjectionRisk, &dry, &ok, &v.Error, &v.LatencyMS, &v.Bytes, &v.Rows, &v.ApprovalID, &v.CallerSessionID, &v.CreatedAt)
	v.DryRun = dry != 0
	v.OK = ok != 0
	return v, err
}
func (r *CallLog) Insert(ctx context.Context, e mcp.NewCallLog) (string, error) {
	id := core.NewID()
	_, err := r.store.Writer.ExecContext(ctx, `INSERT INTO mcp_call_log(`+callColumns+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, e.WorkspaceID, e.ServerID, e.ServerName, e.Tool, e.Direction, e.CallerUserID, e.CallerKind, CapArgsJSON(e.ArgsRedactedJSON), e.Decision, e.DecisionReason, e.RiskLabel, e.InjectionRisk, e.DryRun, e.OK, e.Error, e.LatencyMS, e.Bytes, e.Rows, e.ApprovalID, e.CallerSessionID, now())
	if err != nil {
		return "", dbError("insert call log", err)
	}
	return id, nil
}
func (r *CallLog) Finalize(ctx context.Context, id string, ok bool, failure *string, latency, bytes, rows *int64) error {
	_, err := r.store.Writer.ExecContext(ctx, `UPDATE mcp_call_log SET ok=?,error=?,latency_ms=?,bytes=?,rows=? WHERE id=?`, ok, failure, latency, bytes, rows, id)
	return dbError("finalize call log", err)
}
func (r *CallLog) FinalizeDecision(ctx context.Context, id, decision, reason string) error {
	_, err := r.store.Writer.ExecContext(ctx, `UPDATE mcp_call_log SET decision=?,decision_reason=?,ok=0 WHERE id=?`, decision, reason, id)
	return dbError("finalize call log decision", err)
}

type CallLogQuery struct {
	WorkspaceIDs                           *[]string
	CallerUserID, ServerID, Tool, Decision *string
	Limit, Offset                          int64
}

// Root has nil workspace restriction. With a restriction, workspace-less Otto
// calls are that caller's own; managed-server rows remain for HTTP resource ACL
// filtering. Calls in an inaccessible non-null workspace never use this branch.
func nullWorkspaceClause(scoped bool) string {
	if scoped {
		return `(workspace_id IS NULL AND (server_id IS NOT NULL OR caller_user_id=?))`
	}
	return `workspace_id IS NULL`
}
func callScope(workspaces *[]string, caller *string) (string, []any) {
	where := ""
	args := []any{}
	if workspaces != nil {
		where = ` AND (workspace_id IN (` + placeholders(len(*workspaces)) + `) OR ` + nullWorkspaceClause(caller != nil) + `)`
		for _, id := range *workspaces {
			args = append(args, id)
		}
		if caller != nil {
			args = append(args, *caller)
		}
	}
	return where, args
}
func (r *CallLog) List(ctx context.Context, q CallLogQuery) ([]mcp.CallLogRow, error) {
	if q.WorkspaceIDs != nil && len(*q.WorkspaceIDs) == 0 {
		return []mcp.CallLogRow{}, nil
	}
	where, args := callScope(q.WorkspaceIDs, q.CallerUserID)
	for _, filter := range []struct {
		column string
		value  *string
	}{{"server_id", q.ServerID}, {"tool", q.Tool}, {"decision", q.Decision}} {
		if filter.value != nil {
			where += ` AND ` + filter.column + `=?`
			args = append(args, *filter.value)
		}
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 200
	} else if limit > 1000 {
		limit = 1000
	}
	offset := q.Offset
	if offset < 0 {
		offset = 0
	}
	args = append(args, limit, offset)
	rows, err := r.store.Reader.QueryContext(ctx, `SELECT `+callColumns+` FROM mcp_call_log WHERE 1=1`+where+` ORDER BY created_at DESC LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, dbError("call log list", err)
	}
	defer rows.Close()
	out := []mcp.CallLogRow{}
	for rows.Next() {
		v, err := readCall(rows)
		if err != nil {
			return nil, dbError("call log list", err)
		}
		out = append(out, v)
	}
	return out, dbError("call log list", rows.Err())
}
func (r *CallLog) Stats(ctx context.Context, workspaces *[]string, caller *string) ([]mcp.ToolStats, error) {
	if workspaces != nil && len(*workspaces) == 0 {
		return []mcp.ToolStats{}, nil
	}
	where, args := callScope(workspaces, caller)
	rows, err := r.store.Reader.QueryContext(ctx, `SELECT server_id,server_name,tool,COUNT(*),SUM(CASE WHEN ok=0 THEN 1 ELSE 0 END),AVG(COALESCE(latency_ms,0)),MAX(COALESCE(latency_ms,0)),SUM(COALESCE(bytes,0)),AVG(COALESCE(bytes,0)),MAX(created_at) FROM mcp_call_log WHERE decision!='denied' AND decision!='pending_approval'`+where+` GROUP BY server_id,tool ORDER BY COUNT(*) DESC`, args...)
	if err != nil {
		return nil, dbError("call log stats", err)
	}
	defer rows.Close()
	out := []mcp.ToolStats{}
	for rows.Next() {
		var v mcp.ToolStats
		if err := rows.Scan(&v.ServerID, &v.ServerName, &v.Tool, &v.Calls, &v.Errors, &v.AverageLatencyMS, &v.MaxLatencyMS, &v.TotalBytes, &v.AverageBytes, &v.LastCalledAt); err != nil {
			return nil, dbError("call log stats", err)
		}
		if v.Calls > 0 {
			v.ErrorRate = float64(v.Errors) / float64(v.Calls)
		}
		out = append(out, v)
	}
	return out, dbError("call log stats", rows.Err())
}
