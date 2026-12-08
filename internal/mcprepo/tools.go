package mcprepo

import (
	"context"
	"database/sql"
	"errors"
	"otto/internal/core"
	"otto/internal/mcp"
	"otto/internal/state"
)

type Tools struct{ store *state.Store }

func NewTools(store *state.Store) *Tools { return &Tools{store: store} }

const toolColumns = `id,server_id,name,title,description,input_schema_json,annotations_json,risk_label,injection_risk,mutating,supports_dry_run,enabled,require_approval,risk_overridden,created_at,updated_at`

func readTool(row scanner) (mcp.Tool, error) {
	var v mcp.Tool
	var schema, annotations string
	var mutating, dry, enabled, approval, overridden int64
	err := row.Scan(&v.ID, &v.ServerID, &v.Name, &v.Title, &v.Description, &schema, &annotations, &v.RiskLabel, &v.InjectionRisk, &mutating, &dry, &enabled, &approval, &overridden, &v.CreatedAt, &v.UpdatedAt)
	if err != nil {
		return v, err
	}
	v.InputSchema, err = parseJSON(schema)
	if err != nil {
		return v, err
	}
	v.Annotations, err = parseJSON(annotations)
	if err != nil {
		return v, err
	}
	v.Mutating = mutating != 0
	v.SupportsDryRun = dry != 0
	v.Enabled = enabled != 0
	v.RequireApproval = approval != 0
	v.RiskOverridden = overridden != 0
	return v, nil
}
func (r *Tools) UpsertDiscovered(ctx context.Context, serverID string, tools []mcp.DiscoveredTool) error {
	stamp := now()
	for _, t := range tools {
		var id string
		err := r.store.Reader.QueryRowContext(ctx, `SELECT id FROM mcp_tools WHERE server_id=? AND name=?`, serverID, t.Name).Scan(&id)
		schema, annotations := encode(t.InputSchema, "{}"), encode(t.Annotations, "{}")
		if err == nil {
			_, err = r.store.Writer.ExecContext(ctx, `UPDATE mcp_tools SET title=?,description=?,input_schema_json=?,annotations_json=?,risk_label=CASE WHEN risk_overridden=1 THEN risk_label ELSE ? END,injection_risk=CASE WHEN risk_overridden=1 THEN injection_risk ELSE ? END,mutating=?,supports_dry_run=?,updated_at=? WHERE id=?`, t.Title, t.Description, schema, annotations, t.RiskLabel, t.InjectionRisk, t.Mutating, t.SupportsDryRun, stamp, id)
			if err != nil {
				return dbError("update mcp tool", err)
			}
		} else if errors.Is(err, sql.ErrNoRows) {
			_, err = r.store.Writer.ExecContext(ctx, `INSERT INTO mcp_tools(id,server_id,name,title,description,input_schema_json,annotations_json,risk_label,injection_risk,mutating,supports_dry_run,enabled,require_approval,risk_overridden,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,1,?,0,?,?)`, core.NewID(), serverID, t.Name, t.Title, t.Description, schema, annotations, t.RiskLabel, t.InjectionRisk, t.Mutating, t.SupportsDryRun, t.RiskLabel == "dangerous", stamp, stamp)
			if err != nil {
				return dbError("insert mcp tool", err)
			}
		} else {
			return dbError("lookup mcp tool", err)
		}
	}
	return nil
}
func (r *Tools) Get(ctx context.Context, id string) (mcp.Tool, error) {
	v, err := readTool(r.store.Reader.QueryRowContext(ctx, `SELECT `+toolColumns+` FROM mcp_tools WHERE id=?`, id))
	return v, dbError("mcp tool", err)
}
func (r *Tools) GetByName(ctx context.Context, serverID, name string) (mcp.Tool, error) {
	v, err := readTool(r.store.Reader.QueryRowContext(ctx, `SELECT `+toolColumns+` FROM mcp_tools WHERE server_id=? AND name=?`, serverID, name))
	return v, dbError("mcp tool", err)
}
func (r *Tools) ListForServer(ctx context.Context, serverID string) ([]mcp.Tool, error) {
	rows, err := r.store.Reader.QueryContext(ctx, `SELECT `+toolColumns+` FROM mcp_tools WHERE server_id=? ORDER BY name`, serverID)
	if err != nil {
		return nil, dbError("mcp tools", err)
	}
	defer rows.Close()
	out := []mcp.Tool{}
	for rows.Next() {
		v, err := readTool(rows)
		if err != nil {
			return nil, dbError("mcp tools", err)
		}
		out = append(out, v)
	}
	return out, dbError("mcp tools", rows.Err())
}

type ToolPatch struct {
	Enabled, RequireApproval *bool
	RiskLabel, InjectionRisk *string
}

func (r *Tools) Patch(ctx context.Context, id string, p ToolPatch) (mcp.Tool, error) {
	_, err := r.store.Writer.ExecContext(ctx, `UPDATE mcp_tools SET enabled=COALESCE(?,enabled),require_approval=COALESCE(?,require_approval),risk_label=COALESCE(?,risk_label),injection_risk=COALESCE(?,injection_risk),risk_overridden=CASE WHEN ? OR ? THEN 1 ELSE risk_overridden END,updated_at=? WHERE id=?`, p.Enabled, p.RequireApproval, p.RiskLabel, p.InjectionRisk, p.RiskLabel != nil, p.InjectionRisk != nil, now(), id)
	if err != nil {
		return mcp.Tool{}, dbError("patch mcp tool", err)
	}
	return r.Get(ctx, id)
}
