package mcprepo

import (
	"context"
	"otto/internal/core"
	"otto/internal/mcp"
	"otto/internal/state"
)

type Policies struct{ store *state.Store }

func NewPolicies(store *state.Store) *Policies { return &Policies{store: store} }

const policyColumns = `id,workspace_id,name,enabled,priority,match_json,effect,reason,created_by,created_at,updated_at`

func readPolicy(row scanner) (mcp.PolicyRule, error) {
	var value mcp.PolicyRule
	var enabled int64
	var match string
	err := row.Scan(&value.ID, &value.WorkspaceID, &value.Name, &enabled, &value.Priority, &match, &value.Effect, &value.Reason, &value.CreatedBy, &value.CreatedAt, &value.UpdatedAt)
	if err != nil {
		return value, err
	}
	value.Enabled = enabled != 0
	value.Match, err = parseJSON(match)
	return value, err
}
func (r *Policies) Create(ctx context.Context, n mcp.NewPolicy) (mcp.PolicyRule, error) {
	id, stamp := core.NewID(), now()
	_, err := r.store.Writer.ExecContext(ctx, `INSERT INTO mcp_policies(id,workspace_id,name,enabled,priority,match_json,effect,reason,created_by,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?)`, id, n.WorkspaceID, n.Name, n.Enabled, n.Priority, encode(n.Match, "{}"), n.Effect, n.Reason, n.CreatedBy, stamp, stamp)
	if err != nil {
		return mcp.PolicyRule{}, dbError("create policy", err)
	}
	return r.Get(ctx, id)
}
func (r *Policies) Get(ctx context.Context, id string) (mcp.PolicyRule, error) {
	value, err := readPolicy(r.store.Reader.QueryRowContext(ctx, `SELECT `+policyColumns+` FROM mcp_policies WHERE id=?`, id))
	return value, dbError("policy", err)
}
func (r *Policies) list(ctx context.Context, where string, args ...any) ([]mcp.PolicyRule, error) {
	rows, err := r.store.Reader.QueryContext(ctx, `SELECT `+policyColumns+` FROM mcp_policies `+where+` ORDER BY priority,created_at`, args...)
	if err != nil {
		return nil, dbError("policies", err)
	}
	defer rows.Close()
	out := []mcp.PolicyRule{}
	for rows.Next() {
		value, err := readPolicy(rows)
		if err != nil {
			return nil, dbError("policies", err)
		}
		out = append(out, value)
	}
	return out, dbError("policies", rows.Err())
}
func (r *Policies) List(ctx context.Context, ws *string) ([]mcp.PolicyRule, error) {
	if ws == nil {
		return r.list(ctx, "")
	}
	return r.list(ctx, `WHERE workspace_id IS NULL OR workspace_id=?`, *ws)
}
func (r *Policies) ListApplicable(ctx context.Context, ws string) ([]mcp.PolicyRule, error) {
	return r.list(ctx, `WHERE enabled=1 AND (workspace_id IS NULL OR workspace_id=?)`, ws)
}

type PolicyPatch struct {
	Name           *string
	Enabled        *bool
	Priority       *int64
	Match          *any
	Effect, Reason *string
}

func (r *Policies) Update(ctx context.Context, id string, p PolicyPatch) (mcp.PolicyRule, error) {
	var match any
	if p.Match != nil {
		match = encode(*p.Match, "{}")
	}
	_, err := r.store.Writer.ExecContext(ctx, `UPDATE mcp_policies SET name=COALESCE(?,name),enabled=COALESCE(?,enabled),priority=COALESCE(?,priority),match_json=COALESCE(?,match_json),effect=COALESCE(?,effect),reason=COALESCE(?,reason),updated_at=? WHERE id=?`, p.Name, p.Enabled, p.Priority, match, p.Effect, p.Reason, now(), id)
	if err != nil {
		return mcp.PolicyRule{}, dbError("update policy", err)
	}
	return r.Get(ctx, id)
}
func (r *Policies) Delete(ctx context.Context, id string) error {
	_, err := r.store.Writer.ExecContext(ctx, `DELETE FROM mcp_policies WHERE id=?`, id)
	return dbError("delete policy", err)
}
