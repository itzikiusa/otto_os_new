package mcprepo

import (
	"context"
	"database/sql"
	"errors"
	"otto/internal/core"
	"otto/internal/mcp"
	"otto/internal/state"
	"strings"
	"sync/atomic"
)

var approvalHook atomic.Pointer[func(mcp.ApprovalChange)]

// SetApprovalChangeHook installs the process-wide event adapter. First wins,
// matching source ad-hoc repository construction across all governance writers.
func SetApprovalChangeHook(hook func(mcp.ApprovalChange)) {
	if hook != nil {
		approvalHook.CompareAndSwap(nil, &hook)
	}
}
func approvalChanged(store *state.Store, id, workspace *string, status string) {
	change := mcp.ApprovalChange{ApprovalID: id, WorkspaceID: workspace, Status: status}
	if dispatchScopedApprovalChange(store, change) {
		return
	}
	if hook := approvalHook.Load(); hook != nil {
		(*hook)(mcp.ApprovalChange{ApprovalID: id, WorkspaceID: workspace, Status: status})
	}
}

type Approvals struct{ store *state.Store }

func NewApprovals(store *state.Store) *Approvals { return &Approvals{store: store} }

const approvalColumns = `id,workspace_id,kind,server_id,server_name,tool,title,detail,args_redacted_json,risk_label,status,requested_by,requested_by_kind,requested_by_session_id,decided_by,decision_note,created_at,decided_at,consumed_at,expires_at`

func readApproval(row scanner) (mcp.ApprovalRow, error) {
	var a mcp.ApprovalRow
	err := row.Scan(&a.ID, &a.WorkspaceID, &a.Kind, &a.ServerID, &a.ServerName, &a.Tool, &a.Title, &a.Detail, &a.ArgsRedactedJSON, &a.RiskLabel, &a.Status, &a.RequestedBy, &a.RequestedByKind, &a.RequestedBySessionID, &a.DecidedBy, &a.DecisionNote, &a.CreatedAt, &a.DecidedAt, &a.ConsumedAt, &a.ExpiresAt)
	return a, err
}
func (r *Approvals) Create(ctx context.Context, n mcp.NewApproval) (mcp.ApprovalRow, error) {
	id := core.NewID()
	_, err := r.store.Writer.ExecContext(ctx, `INSERT INTO mcp_approvals(id,workspace_id,kind,server_id,server_name,tool,title,detail,args_redacted_json,args_hash,risk_label,status,requested_by,requested_by_kind,requested_by_session_id,created_at,expires_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,'pending',?,?,?,?,?)`, id, n.WorkspaceID, n.Kind, n.ServerID, n.ServerName, n.Tool, n.Title, n.Detail, n.ArgsRedactedJSON, n.ArgsHash, n.RiskLabel, n.RequestedBy, n.RequestedByKind, n.RequestedBySessionID, now(), n.ExpiresAt)
	if err != nil {
		return mcp.ApprovalRow{}, dbError("create approval", err)
	}
	a, err := r.Get(ctx, id)
	if err == nil {
		approvalChanged(r.store, &a.ID, a.WorkspaceID, a.Status)
	}
	return a, err
}
func (r *Approvals) Get(ctx context.Context, id string) (mcp.ApprovalRow, error) {
	a, err := readApproval(r.store.Reader.QueryRowContext(ctx, `SELECT `+approvalColumns+` FROM mcp_approvals WHERE id=?`, id))
	return a, dbError("approval", err)
}
func (r *Approvals) query(ctx context.Context, where string, args ...any) ([]mcp.ApprovalRow, error) {
	rows, err := r.store.Reader.QueryContext(ctx, `SELECT `+approvalColumns+` FROM mcp_approvals `+where, args...)
	if err != nil {
		return nil, dbError("approvals", err)
	}
	defer rows.Close()
	out := []mcp.ApprovalRow{}
	for rows.Next() {
		a, err := readApproval(rows)
		if err != nil {
			return nil, dbError("approvals", err)
		}
		out = append(out, a)
	}
	return out, dbError("approvals", rows.Err())
}
func placeholders(n int) string { return strings.TrimSuffix(strings.Repeat("?,", n), ",") }
func (r *Approvals) GetMany(ctx context.Context, ids []string) ([]mcp.ApprovalRow, error) {
	if len(ids) == 0 {
		return []mcp.ApprovalRow{}, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return r.query(ctx, `WHERE id IN (`+placeholders(len(ids))+`)`, args...)
}
func approvalScope(workspaces *[]string, status *string) (string, []any) {
	where := `WHERE 1=1`
	args := []any{}
	if workspaces != nil {
		where += ` AND (workspace_id IN (` + placeholders(len(*workspaces)) + `) OR workspace_id IS NULL)`
		for _, id := range *workspaces {
			args = append(args, id)
		}
	}
	if status != nil {
		where += ` AND status=?`
		args = append(args, *status)
		if *status == "pending" {
			where += ` AND (expires_at IS NULL OR expires_at>?)`
			args = append(args, now())
		}
	}
	return where, args
}
func (r *Approvals) List(ctx context.Context, workspaces *[]string, status *string, limit int64) ([]mcp.ApprovalRow, error) {
	if workspaces != nil && len(*workspaces) == 0 {
		return []mcp.ApprovalRow{}, nil
	}
	where, args := approvalScope(workspaces, status)
	if limit <= 0 {
		limit = 200
	} else if limit > 1000 {
		limit = 1000
	}
	args = append(args, limit)
	return r.query(ctx, where+` ORDER BY created_at DESC LIMIT ?`, args...)
}
func (r *Approvals) Decide(ctx context.Context, id string, approved bool, decidedBy string, note *string) (mcp.ApprovalRow, error) {
	current, err := r.Get(ctx, id)
	if err != nil {
		return current, err
	}
	if current.Status != "pending" {
		return mcp.ApprovalRow{}, core.Error{Kind: core.Conflict, Detail: "approval is already " + current.Status}
	}
	stamp := now()
	if current.ExpiresAt != nil && *current.ExpiresAt <= stamp {
		return mcp.ApprovalRow{}, r.expireDecision(ctx, current, stamp)
	}
	if current.RequestedBy != nil && *current.RequestedBy == decidedBy && !current.RequesterMayDecide() {
		return mcp.ApprovalRow{}, core.Error{Kind: core.Invalid, Detail: "the requester cannot approve their own request (separation of duties)"}
	}
	status := "denied"
	if approved {
		status = "approved"
	}
	result, err := r.store.Writer.ExecContext(ctx, `UPDATE mcp_approvals SET status=?,decided_by=?,decision_note=?,decided_at=? WHERE id=? AND status='pending' AND (expires_at IS NULL OR expires_at>?)`, status, decidedBy, note, stamp, id, stamp)
	if err != nil {
		return mcp.ApprovalRow{}, dbError("decide approval", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return mcp.ApprovalRow{}, dbError("decide approval", err)
	}
	if changed != 1 {
		latest, err := r.Get(ctx, id)
		if err != nil {
			return mcp.ApprovalRow{}, err
		}
		if latest.Status == "pending" && latest.ExpiresAt != nil && *latest.ExpiresAt <= stamp {
			return mcp.ApprovalRow{}, r.expireDecision(ctx, latest, stamp)
		}
		if latest.Status == "expired" {
			return mcp.ApprovalRow{}, core.Error{Kind: core.Conflict, Detail: "approval has expired"}
		}
		return mcp.ApprovalRow{}, core.Error{Kind: core.Conflict, Detail: "approval was already decided"}
	}
	a, err := r.Get(ctx, id)
	if err == nil {
		approvalChanged(r.store, &a.ID, a.WorkspaceID, a.Status)
	}
	return a, err
}

func (r *Approvals) expireDecision(ctx context.Context, approval mcp.ApprovalRow, stamp string) error {
	result, err := r.store.Writer.ExecContext(ctx, `UPDATE mcp_approvals SET status='expired' WHERE id=? AND status='pending' AND expires_at IS NOT NULL AND expires_at<=?`, approval.ID, stamp)
	if err != nil {
		return dbError("expire approval", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return dbError("expire approval", err)
	}
	if changed == 1 {
		approvalChanged(r.store, &approval.ID, approval.WorkspaceID, "expired")
	}
	return core.Error{Kind: core.Conflict, Detail: "approval has expired"}
}

// SessionConstraint represents source Option<Option<session>>: nil constraint
// means legacy unrestricted lookup; a present nil SessionID requires SQL NULL.
type SessionConstraint = mcp.SessionConstraint
type ApprovalBinding = mcp.ApprovalBinding

func (r *Approvals) find(ctx context.Context, b ApprovalBinding, pending bool) (*string, error) {
	status, requester, order, label := "approved", `requested_by IS ?`, `decided_at`, `find approval`
	consumed := ` AND consumed_at IS NULL`
	if pending {
		status = "pending"
		requester = `requested_by = ?`
		order = "created_at"
		label = "find pending approval"
		consumed = ""
	}
	var session *string
	bound := b.Session != nil
	if bound {
		session = b.Session.SessionID
	}
	var id string
	err := r.store.Reader.QueryRowContext(ctx, `SELECT id FROM mcp_approvals WHERE status=?`+consumed+` AND tool=? AND args_hash=? AND `+requester+` AND (?=0 OR requested_by_session_id IS ?) AND (server_id IS ? OR server_id=?) AND (workspace_id IS ? OR workspace_id=?) AND (expires_at IS NULL OR expires_at>?) ORDER BY `+order+` DESC LIMIT 1`, status, b.Tool, b.ArgsHash, b.RequestedBy, bound, session, b.ServerID, b.ServerID, b.WorkspaceID, b.WorkspaceID, now()).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, dbError(label, err)
	}
	return &id, nil
}
func (r *Approvals) FindUsable(ctx context.Context, binding ApprovalBinding) (*string, error) {
	return r.find(ctx, binding, false)
}
func (r *Approvals) FindPending(ctx context.Context, binding ApprovalBinding) (*string, error) {
	return r.find(ctx, binding, true)
}
func (r *Approvals) Consume(ctx context.Context, id string) (bool, error) {
	result, err := r.store.Writer.ExecContext(ctx, `UPDATE mcp_approvals SET status='consumed',consumed_at=? WHERE id=? AND status='approved' AND consumed_at IS NULL AND (expires_at IS NULL OR expires_at>?)`, now(), id, now())
	if err != nil {
		return false, dbError("consume approval", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return false, dbError("consume approval", err)
	}
	if changed == 1 {
		approvalChanged(r.store, &id, nil, "consumed")
	}
	return changed == 1, nil
}
func (r *Approvals) ExpireStale(ctx context.Context) (int64, error) {
	result, err := r.store.Writer.ExecContext(ctx, `UPDATE mcp_approvals SET status='expired' WHERE status='pending' AND expires_at IS NOT NULL AND expires_at<=?`, now())
	if err != nil {
		return 0, dbError("expire approvals", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return 0, dbError("expire approvals", err)
	}
	if changed > 0 {
		approvalChanged(r.store, nil, nil, "expired")
	}
	return changed, nil
}

// ApprovalCount has no list limit. WorkspaceID is set for workspace groups.
type ApprovalCount struct {
	WorkspaceID, ServerID, Tool *string
	Count                       int64
}

func (r *Approvals) CountByServerTool(ctx context.Context, workspaces *[]string, status *string) ([]ApprovalCount, error) {
	return r.countApprovals(ctx, workspaces, status, "NULL")
}

func (r *Approvals) CountByWorkspaceServerTool(ctx context.Context, workspaces *[]string, status *string) ([]ApprovalCount, error) {
	return r.countApprovals(ctx, workspaces, status, "workspace_id")
}

func (r *Approvals) countApprovals(ctx context.Context, workspaces *[]string, status *string, workspaceColumn string) ([]ApprovalCount, error) {
	if workspaces != nil && len(*workspaces) == 0 {
		return []ApprovalCount{}, nil
	}
	where, args := approvalScope(workspaces, status)
	group := workspaceColumn + `,server_id,tool`
	rows, err := r.store.Reader.QueryContext(ctx, `SELECT `+group+`,COUNT(*) FROM mcp_approvals `+where+` GROUP BY `+group, args...)
	if err != nil {
		return nil, dbError("approval counts", err)
	}
	defer rows.Close()
	out := []ApprovalCount{}
	for rows.Next() {
		var value ApprovalCount
		if err := rows.Scan(&value.WorkspaceID, &value.ServerID, &value.Tool, &value.Count); err != nil {
			return nil, dbError("approval counts", err)
		}
		out = append(out, value)
	}
	return out, dbError("approval counts", rows.Err())
}
