package mcprepo

import (
	"context"
	"database/sql"
	"otto/internal/core"
	"otto/internal/mcp"
	"otto/internal/state"
)

type Allowlist struct{ store *state.Store }

func NewAllowlist(store *state.Store) *Allowlist { return &Allowlist{store: store} }
func (r *Allowlist) ListForWorkspace(ctx context.Context, ws string) ([]mcp.AllowlistEntry, error) {
	rows, err := r.store.Reader.QueryContext(ctx, `SELECT id,workspace_id,server_id,tool_name,mode,created_by,created_at FROM mcp_allowlist WHERE workspace_id=?`, ws)
	if err != nil {
		return nil, dbError("mcp allowlist", err)
	}
	defer rows.Close()
	out := []mcp.AllowlistEntry{}
	for rows.Next() {
		var v mcp.AllowlistEntry
		if err := rows.Scan(&v.ID, &v.WorkspaceID, &v.ServerID, &v.ToolName, &v.Mode, &v.CreatedBy, &v.CreatedAt); err != nil {
			return nil, dbError("mcp allowlist", err)
		}
		out = append(out, v)
	}
	return out, dbError("mcp allowlist", rows.Err())
}
func (r *Allowlist) ReplaceForWorkspace(ctx context.Context, ws string, entries []mcp.NewAllowlistEntry, createdBy string) error {
	stamp := now()
	err := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM mcp_allowlist WHERE workspace_id=?`, ws); err != nil {
			return dbError("clear allowlist", err)
		}
		for _, e := range entries {
			_, err := tx.ExecContext(ctx, `INSERT INTO mcp_allowlist(id,workspace_id,server_id,tool_name,mode,created_by,created_at) VALUES(?,?,?,?,?,?,?)`, core.NewID(), ws, e.ServerID, e.ToolName, e.Mode, createdBy, stamp)
			if err != nil {
				return dbError("insert allowlist", err)
			}
		}
		return nil
	})
	return dbError("allowlist tx", err)
}
func (r *Allowlist) Resolve(ctx context.Context, ws, serverID, tool string) (*string, error) {
	rows, err := r.store.Reader.QueryContext(ctx, `SELECT tool_name,mode FROM mcp_allowlist WHERE workspace_id=? AND server_id=?`, ws, serverID)
	if err != nil {
		return nil, dbError("resolve allowlist", err)
	}
	defer rows.Close()
	allow := false
	for rows.Next() {
		var name *string
		var mode string
		if err := rows.Scan(&name, &mode); err != nil {
			return nil, dbError("resolve allowlist", err)
		}
		if name == nil || *name == tool {
			if mode == "deny" {
				value := "deny"
				return &value, nil
			}
			if mode == "allow" {
				allow = true
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, dbError("resolve allowlist", err)
	}
	if allow {
		value := "allow"
		return &value, nil
	}
	return nil, nil
}
