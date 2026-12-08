package mcphttp

import (
	"otto/internal/mcp"
	"otto/internal/mcprepo"
)

type auditPage struct {
	Rows       []mcp.CallLogRow `json:"rows"`
	NextOffset int64            `json:"next_offset"`
	HasMore    bool             `json:"has_more"`
}

func (h *Handler) listAudit(c *call) (any, error) {
	ws, err := c.accessibleWorkspaces()
	if err != nil {
		return nil, err
	}
	var me *string
	if ws != nil {
		me = &c.a.EffectiveUser.ID
	}
	q, err := query(c, "server_id", "tool", "decision", "limit", "offset", "paged")
	if err != nil {
		return nil, err
	}
	limit, err := q.integer(c, "limit", 200)
	if err != nil {
		return nil, err
	}
	offset, err := q.integer(c, "offset", 0)
	if err != nil {
		return nil, err
	}
	paged, err := q.boolean(c, "paged")
	if err != nil {
		return nil, err
	}
	raw, err := mcprepo.NewCallLog(h.options.Store).List(c.r.Context(), mcprepo.CallLogQuery{WorkspaceIDs: ws, CallerUserID: me, ServerID: q.optional("server_id"), Tool: q.optional("tool"), Decision: q.optional("decision"), Limit: limit, Offset: offset})
	if err != nil {
		return nil, err
	}
	visible := []mcp.CallLogRow{}
	memo := visibilityMemo{}
	bound := map[string]*visibilityMemo{}
	for _, row := range raw {
		visibility := &memo
		if ws != nil && row.WorkspaceID != nil {
			// SQL already restricted the event to the caller's workspaces.
			// Check current discovery against the workspace that ran this call.
			workspace := *row.WorkspaceID
			visibility = bound[workspace]
			if visibility == nil {
				visibility = &visibilityMemo{workspace: workspace}
				bound[workspace] = visibility
			}
		}
		allowed, err := visibility.visible(c, row.ServerID, &row.Tool)
		if err != nil {
			return nil, err
		}
		if allowed {
			visible = append(visible, row)
		}
	}
	if !paged {
		return visible, nil
	}
	if limit <= 0 {
		limit = 200
	} else if limit > 1000 {
		limit = 1000
	}
	if offset < 0 {
		offset = 0
	}
	return auditPage{Rows: visible, NextOffset: offset + int64(len(raw)), HasMore: int64(len(raw)) >= limit}, nil
}
func (h *Handler) stats(c *call) (any, error) {
	ws, err := c.accessibleWorkspaces()
	if err != nil {
		return nil, err
	}
	var me *string
	if ws != nil {
		me = &c.a.EffectiveUser.ID
	}
	rows, err := mcprepo.NewCallLog(h.options.Store).Stats(c.r.Context(), ws, me)
	if err != nil {
		return nil, err
	}
	visible := []mcp.ToolStats{}
	memo := visibilityMemo{}
	for _, row := range rows {
		allowed, err := memo.visible(c, row.ServerID, &row.Tool)
		if err != nil {
			return nil, err
		}
		if allowed {
			visible = append(visible, row)
		}
	}
	return visible, nil
}
