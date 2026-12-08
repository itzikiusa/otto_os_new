package mcprepo

import (
	"context"
	"database/sql"
	"otto/internal/core"
	"otto/internal/workspaces"
	"slices"
)

const homeScopeColumns = `,0,'[]'`
const savedScopeColumns = `,s.all_workspaces,(SELECT json_group_array(workspace_id) FROM (
	SELECT workspace_id FROM mcp_server_workspaces WHERE server_id=s.id ORDER BY workspace_id
))`

// HasReachableEditor checks the role floor for legacy MCP invocation. A
// destination-specific call must still admit its selected workspace.
func (r *Registry) HasReachableEditor(ctx context.Context, serverID, userID string) (bool, error) {
	hasScope, err := r.HasWorkspaceScope(ctx)
	if err != nil {
		return false, err
	}
	reach := `s.workspace_id=m.workspace_id`
	if hasScope {
		reach = availableIn("m.workspace_id")
	}
	var reachable bool
	// Scratch supplies its implicit Editor role only for the home workspace.
	err = r.store.Reader.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM mcp_servers s WHERE s.id=?1 AND (s.workspace_id=?2 OR EXISTS (
			SELECT 1 FROM workspace_members m WHERE m.user_id=?3 AND m.role IN ('editor','admin')
			  AND `+reach+`)))`, serverID, workspaces.ScratchWorkspaceID, userID).Scan(&reachable)
	return reachable, dbError("mcp workspace editor", err)
}

type ScopePatch struct {
	AllWorkspaces      *bool
	SharedWorkspaceIDs *[]string
	Owner              bool
}

type savedScope struct {
	all    bool
	shared []string
}

// CheckScopePatch validates scope before an API edit can update credentials.
// Update resolves the same patch inside the write transaction.
func (r *Registry) CheckScopePatch(ctx context.Context, id string, p ScopePatch) error {
	schema, err := r.HasWorkspaceScope(ctx)
	if err != nil {
		return err
	}
	_, err = scopeChange(ctx, r.store.Reader, id, schema, p)
	return err
}

func scopeChange(ctx context.Context, q serverQueryer, id string, hasSchema bool, p ScopePatch) (*savedScope, error) {
	current, err := getServer(ctx, q, id, hasSchema)
	if err != nil {
		return nil, err
	}
	all := current.AllWorkspaces
	if p.AllWorkspaces != nil {
		all = *p.AllWorkspaces
	}
	shared := current.SharedWorkspaceIDs
	if p.SharedWorkspaceIDs != nil {
		shared = *p.SharedWorkspaceIDs
	}
	if all {
		shared = nil
	} else {
		shared = slices.DeleteFunc(slices.Clone(shared), func(id string) bool { return id == current.WorkspaceID })
		slices.Sort(shared)
		shared = slices.Compact(shared)
	}
	if all == current.AllWorkspaces && slices.Equal(shared, current.SharedWorkspaceIDs) {
		return nil, nil
	}
	if !p.Owner {
		return nil, core.Error{Kind: core.Forbidden, Detail: "only the owner can change where an MCP server is available"}
	}
	if (all || len(shared) > 0) && !current.Managed {
		return nil, core.Error{Kind: core.Invalid, Detail: "a server that runs directly stays in its home workspace: run it through Otto first to share it"}
	}
	if !hasSchema {
		return nil, core.Error{Kind: core.Invalid, Detail: "MCP workspace sharing is unavailable for this profile"}
	}
	for _, workspace := range shared {
		var known bool
		if err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM workspaces WHERE id=?)`, workspace).Scan(&known); err != nil {
			return nil, dbError("mcp scope", err)
		}
		if !known || workspace == workspaces.ScratchWorkspaceID {
			return nil, core.Error{Kind: core.Invalid, Detail: "unknown workspace " + workspace}
		}
	}
	return &savedScope{all: all, shared: shared}, nil
}

func (s savedScope) write(ctx context.Context, tx *sql.Tx, id string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE mcp_servers SET all_workspaces=? WHERE id=?`, s.all, id); err != nil {
		return dbError("mcp scope", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM mcp_server_workspaces WHERE server_id=?`, id); err != nil {
		return dbError("mcp scope", err)
	}
	for _, workspace := range s.shared {
		if _, err := tx.ExecContext(ctx, `INSERT INTO mcp_server_workspaces(server_id,workspace_id) VALUES(?,?)`, id, workspace); err != nil {
			return dbError("mcp scope", err)
		}
	}
	return nil
}
