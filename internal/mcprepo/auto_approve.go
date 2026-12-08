package mcprepo

import (
	"context"
	"otto/internal/core"
	"otto/internal/mcp"
	"otto/internal/state"
)

type AutoApprove struct{ store *state.Store }

func NewAutoApprove(store *state.Store) *AutoApprove { return &AutoApprove{store: store} }

const autoColumns = `id,name,enabled,scope,workspace_id,session_id,target_kind,target,allow_irreversible,note,created_by,created_at,updated_at`

func readAuto(row scanner) (mcp.AutoApproveRule, error) {
	var v mcp.AutoApproveRule
	var enabled, irreversible int64
	err := row.Scan(&v.ID, &v.Name, &enabled, &v.Scope, &v.WorkspaceID, &v.SessionID, &v.TargetKind, &v.Target, &irreversible, &v.Note, &v.CreatedBy, &v.CreatedAt, &v.UpdatedAt)
	v.Enabled = enabled != 0
	v.AllowIrreversible = irreversible != 0
	return v, err
}
func (r *AutoApprove) query(ctx context.Context, suffix string, args ...any) ([]mcp.AutoApproveRule, error) {
	rows, err := r.store.Reader.QueryContext(ctx, `SELECT `+autoColumns+` FROM mcp_auto_approve_rules `+suffix, args...)
	if err != nil {
		return nil, dbError("auto-approve rules", err)
	}
	defer rows.Close()
	out := []mcp.AutoApproveRule{}
	for rows.Next() {
		value, err := readAuto(rows)
		if err != nil {
			return nil, dbError("auto-approve rules", err)
		}
		out = append(out, value)
	}
	return out, dbError("auto-approve rules", rows.Err())
}
func (r *AutoApprove) List(ctx context.Context) ([]mcp.AutoApproveRule, error) {
	return r.query(ctx, `ORDER BY CASE scope WHEN 'global' THEN 0 WHEN 'workspace' THEN 1 ELSE 2 END,created_at,id`)
}
func (r *AutoApprove) ListApplicable(ctx context.Context, workspace, session *string) ([]mcp.AutoApproveRule, error) {
	w, s := "", ""
	if workspace != nil {
		w = *workspace
	}
	if session != nil {
		s = *session
	}
	return r.query(ctx, `WHERE enabled=1 AND (scope='global' OR (scope='workspace' AND workspace_id=?) OR (scope='session' AND session_id=?)) ORDER BY created_at,id`, w, s)
}
func (r *AutoApprove) Get(ctx context.Context, id string) (mcp.AutoApproveRule, error) {
	v, err := readAuto(r.store.Reader.QueryRowContext(ctx, `SELECT `+autoColumns+` FROM mcp_auto_approve_rules WHERE id=?`, id))
	return v, dbError("auto-approve rule", err)
}
func (r *AutoApprove) Create(ctx context.Context, n mcp.NewAutoApproveRule) (mcp.AutoApproveRule, error) {
	id, stamp := core.NewID(), now()
	_, err := r.store.Writer.ExecContext(ctx, `INSERT INTO mcp_auto_approve_rules(id,name,enabled,scope,workspace_id,session_id,target_kind,target,allow_irreversible,note,created_by,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, n.Name, n.Enabled, n.Scope, n.WorkspaceID, n.SessionID, n.TargetKind, n.Target, n.AllowIrreversible, n.Note, n.CreatedBy, stamp, stamp)
	if err != nil {
		return mcp.AutoApproveRule{}, uniqueError("create auto-approve rule", "an auto-approve rule for this target already exists in that scope", err)
	}
	return r.Get(ctx, id)
}

type AutoApprovePatch struct {
	Name                       *string
	Enabled, AllowIrreversible *bool
	Note                       *string
}

func (r *AutoApprove) Update(ctx context.Context, id string, p AutoApprovePatch) (mcp.AutoApproveRule, error) {
	cur, err := r.Get(ctx, id)
	if err != nil {
		return cur, err
	}
	if p.Name != nil {
		cur.Name = *p.Name
	}
	if p.Enabled != nil {
		cur.Enabled = *p.Enabled
	}
	if p.AllowIrreversible != nil {
		cur.AllowIrreversible = *p.AllowIrreversible
	}
	if p.Note != nil {
		cur.Note = p.Note
	}
	_, err = r.store.Writer.ExecContext(ctx, `UPDATE mcp_auto_approve_rules SET name=?,enabled=?,allow_irreversible=?,note=?,updated_at=? WHERE id=?`, cur.Name, cur.Enabled, cur.AllowIrreversible, cur.Note, now(), id)
	if err != nil {
		return mcp.AutoApproveRule{}, dbError("update auto-approve rule", err)
	}
	return r.Get(ctx, id)
}
func (r *AutoApprove) Delete(ctx context.Context, id string) error {
	result, err := r.store.Writer.ExecContext(ctx, `DELETE FROM mcp_auto_approve_rules WHERE id=?`, id)
	if err != nil {
		return dbError("delete auto-approve rule", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return dbError("delete auto-approve rule", err)
	}
	if n == 0 {
		return core.Error{Kind: core.NotFound, Detail: "auto-approve rule"}
	}
	return nil
}
