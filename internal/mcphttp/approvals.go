package mcphttp

import (
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/mcp"
	"otto/internal/mcprepo"
)

func (c *call) accessibleWorkspaces() (*[]string, error) {
	if c.a.EffectiveUser.IsRoot {
		return nil, nil
	}
	rows, err := c.h.options.Store.Reader.QueryContext(c.r.Context(), `SELECT workspace_id FROM workspace_members WHERE user_id=?`, c.a.EffectiveUser.ID)
	if err != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "accessible ws: " + err.Error()}
	}
	defer rows.Close()
	workspaces := []string{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, core.Error{Kind: core.Internal, Detail: "accessible ws: " + err.Error()}
		}
		workspaces = append(workspaces, id)
	}
	if err = rows.Err(); err != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "accessible ws: " + err.Error()}
	}
	return &workspaces, nil
}

type approvalVisibility map[string]*visibilityMemo

func (v approvalVisibility) visible(c *call, workspaceID, serverID, tool *string) (bool, error) {
	workspace := ""
	if !c.a.EffectiveUser.IsRoot && workspaceID != nil {
		workspace = *workspaceID
	}
	memo := v[workspace]
	if memo == nil {
		memo = &visibilityMemo{workspace: workspace}
		v[workspace] = memo
	}
	return memo.visible(c, serverID, tool)
}

func (h *Handler) listApprovals(c *call) (any, error) {
	ws, err := c.accessibleWorkspaces()
	if err != nil {
		return nil, err
	}
	q, err := query(c, "status")
	if err != nil {
		return nil, err
	}
	rows, err := mcprepo.NewApprovals(h.options.Store).List(c.r.Context(), ws, q.optional("status"), 200)
	if err != nil {
		return nil, err
	}
	visible := []mcp.ApprovalRow{}
	visibility := approvalVisibility{}
	for _, row := range rows {
		allowed, err := visibility.visible(c, row.WorkspaceID, row.ServerID, row.Tool)
		if err != nil {
			return nil, err
		}
		if allowed {
			visible = append(visible, row)
		}
	}
	return visible, nil
}
func (h *Handler) countApprovals(c *call) (any, error) {
	ws, err := c.accessibleWorkspaces()
	if err != nil {
		return nil, err
	}
	q, err := query(c, "status")
	if err != nil {
		return nil, err
	}
	repo := mcprepo.NewApprovals(h.options.Store)
	status := q.optional("status")
	var groups []mcprepo.ApprovalCount
	if ws == nil {
		groups, err = repo.CountByServerTool(c.r.Context(), nil, status)
	} else {
		groups, err = repo.CountByWorkspaceServerTool(c.r.Context(), ws, status)
	}
	if err != nil {
		return nil, err
	}
	var count int64
	visibility := approvalVisibility{}
	for _, row := range groups {
		allowed, err := visibility.visible(c, row.WorkspaceID, row.ServerID, row.Tool)
		if err != nil {
			return nil, err
		}
		if allowed {
			count += row.Count
		}
	}
	return map[string]any{"count": count}, nil
}
func (h *Handler) decideApproval(c *call) (any, error) {
	var req mcp.DecideReq
	if err := decode(c, mcp.DecideReqSchema, &req); err != nil {
		return nil, err
	}
	if !human(c.a) {
		return nil, forbidden("approvals can only be decided by a person signed in to Otto — an agent session's or MCP credential cannot approve requests")
	}
	repo := mcprepo.NewApprovals(h.options.Store)
	approval, err := repo.Get(c.r.Context(), c.params["id"])
	if err != nil {
		return nil, err
	}
	if c.a.RealUser.ID != c.a.EffectiveUser.ID && approval.RequestedBy != nil && *approval.RequestedBy == c.a.RealUser.ID && !approval.RequesterMayDecide() {
		return nil, forbidden("requester cannot approve through impersonation")
	}
	if approval.ServerID == nil && approval.WorkspaceID != nil {
		if err = c.requireWS(*approval.WorkspaceID, auth.Editor); err != nil {
			return nil, err
		}
	}
	if approval.ServerID != nil {
		server, err := h.registry.Get(c.r.Context(), *approval.ServerID)
		if err != nil {
			return nil, err
		}
		if approval.WorkspaceID != nil && *approval.WorkspaceID != server.WorkspaceID {
			_, err = c.requireSharedResource(server, *approval.WorkspaceID, "approve", approval.Tool, auth.Editor)
		} else {
			err = c.requireResource(server, "approve", approval.Tool, auth.Editor)
		}
		if err != nil {
			return nil, err
		}
	}
	return repo.Decide(c.r.Context(), approval.ID, req.Approved, c.a.EffectiveUser.ID, req.Note)
}
