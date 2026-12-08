package workgraph

import (
	"context"
	"otto/internal/chronotime"
	"otto/internal/core"
)

func (r *Repo) RequestApproval(ctx context.Context, workspace, id string, reason *string, by string) (WorkApproval, error) {
	aid, now := core.NewID(), chronotime.Now().RFC3339()
	_, e := r.write(ctx, "request approval", "INSERT INTO work_approvals(id,work_item_id,workspace_id,status,reason,requested_by,requested_at) VALUES(?,?,?,?,?,?,?)", aid, id, workspace, ApprovalPending, reason, by, now)
	if e != nil {
		return WorkApproval{}, e
	}
	return r.getApproval(ctx, aid)
}
func (r *Repo) getApproval(ctx context.Context, id string) (WorkApproval, error) {
	v, e := scanApproval(r.reader.QueryRowContext(ctx, "SELECT "+approvalColumns+" FROM work_approvals WHERE id=?", id))
	return v, dbError("approval", e)
}
func (r *Repo) DecideApproval(ctx context.Context, workspace, id string, status ApprovalStatus, by string, note *string) (WorkApproval, error) {
	res, e := r.write(ctx, "decide approval", "UPDATE work_approvals SET status=?,decided_by=?,decided_at=?,decision_note=? WHERE id=? AND workspace_id=? AND status='pending'", status, by, chronotime.Now().RFC3339(), note, id, workspace)
	if e != nil {
		return WorkApproval{}, e
	}
	n, e := res.RowsAffected()
	if e != nil {
		return WorkApproval{}, dbError("decide approval", e)
	}
	if n == 0 {
		return WorkApproval{}, core.Error{Kind: core.Conflict, Detail: "approval " + id + " not pending or not found"}
	}
	return r.getApproval(ctx, id)
}
func (r *Repo) ApprovalsFor(ctx context.Context, id string) ([]WorkApproval, error) {
	return readList(ctx, r, "list approvals", "SELECT "+approvalColumns+" FROM work_approvals WHERE work_item_id=? ORDER BY requested_at DESC", scanApproval, id)
}
