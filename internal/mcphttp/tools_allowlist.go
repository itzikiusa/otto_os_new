package mcphttp

import (
	"errors"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/mcp"
	"otto/internal/mcprepo"
)

func (h *Handler) patchTool(c *call) (any, error) {
	var req mcp.PatchToolReq
	if err := decode(c, mcp.PatchToolReqSchema, &req); err != nil {
		return nil, err
	}
	tool, err := h.tools.Get(c.r.Context(), c.params["tool_id"])
	if err != nil {
		return nil, err
	}
	server, err := h.registry.Get(c.r.Context(), tool.ServerID)
	if err != nil {
		return nil, err
	}
	if err = c.requireResource(server, "configure", &tool.Name, auth.Editor); err != nil {
		return nil, err
	}
	return h.tools.Patch(c.r.Context(), tool.ID, mcprepo.ToolPatch{Enabled: req.Enabled, RequireApproval: req.RequireApproval, RiskLabel: req.RiskLabel, InjectionRisk: req.InjectionRisk})
}

// Each list request loads live server policies and caller inputs once, retaining
// the source's per-(server, optional tool) visibility decisions only locally.
type visibilityServer struct {
	server mcp.ServerDetail
	policy access.AccessPolicy
}
type visibilityKey struct {
	server, tool string
	hasTool      bool
}
type visibilityMemo struct {
	workspace string
	servers   map[string]*visibilityServer
	verdicts  map[visibilityKey]bool
	caller    mcp.CallerAccess
}

func (m *visibilityMemo) visible(c *call, serverID, tool *string) (bool, error) {
	if serverID == nil {
		return true, nil
	}
	if m.servers == nil {
		m.servers = map[string]*visibilityServer{}
		m.verdicts = map[visibilityKey]bool{}
	}
	key := visibilityKey{server: *serverID}
	if tool != nil {
		key.tool = *tool
		key.hasTool = true
	}
	if verdict, ok := m.verdicts[key]; ok {
		return verdict, nil
	}
	loaded, ok := m.servers[*serverID]
	if !ok {
		server, err := c.h.registry.Get(c.r.Context(), *serverID)
		if err != nil {
			if !isNotFound(err) {
				return false, err
			}
		} else {
			if m.workspace != "" && server.WorkspaceID != m.workspace {
				reachable, err := c.h.registry.IsAvailable(c.r.Context(), server.ID, m.workspace)
				if err != nil {
					return false, err
				}
				if !reachable {
					m.servers[*serverID] = nil
					return false, nil
				}
			}
			policy, err := c.h.resources.GetLivePolicy(c.r.Context(), access.MCPServer, *serverID)
			if err != nil {
				if !isNotFound(err) {
					return false, err
				}
			} else {
				loaded = &visibilityServer{server: server, policy: policy}
			}
		}
		m.servers[*serverID] = loaded
	}
	verdict := false
	if loaded != nil {
		workspace := m.workspace
		if workspace == "" {
			workspace = loaded.server.WorkspaceID
		}
		allowed, err := c.h.authorizer.AllowedInWorkspace(c.r.Context(), &m.caller, loaded.policy, loaded.server, c.a.EffectiveUser, workspace, []mcp.ResourceCheck{{Operation: "discover", Child: tool}})
		if err != nil {
			return false, err
		}
		verdict = allowed[0]
	}
	m.verdicts[key] = verdict
	return verdict, nil
}
func isNotFound(err error) bool {
	var problem core.Error
	return errors.As(err, &problem) && problem.Kind == core.NotFound
}

func (h *Handler) getAllowlist(c *call) (any, error) {
	ws := c.params["wid"]
	if err := c.requireWS(ws, auth.Viewer); err != nil {
		return nil, err
	}
	rows, err := mcprepo.NewAllowlist(h.options.Store).ListForWorkspace(c.r.Context(), ws)
	if err != nil {
		return nil, err
	}
	visible := []mcp.AllowlistEntry{}
	memo := visibilityMemo{workspace: ws}
	for _, row := range rows {
		allowed, err := memo.visible(c, &row.ServerID, row.ToolName)
		if err != nil {
			return nil, err
		}
		if allowed {
			visible = append(visible, row)
		}
	}
	return visible, nil
}
func (h *Handler) setAllowlist(c *call) (any, error) {
	var req mcp.SetAllowlistReq
	if err := decode(c, mcp.SetAllowlistReqSchema, &req); err != nil {
		return nil, err
	}
	ws := c.params["wid"]
	if err := c.requireWS(ws, auth.Editor); err != nil {
		return nil, err
	}
	entries := make([]mcp.NewAllowlistEntry, 0, len(req.Entries))
	for _, entry := range req.Entries {
		server, err := h.registry.Get(c.r.Context(), entry.ServerID)
		if err != nil {
			return nil, err
		}
		if server.WorkspaceID != ws {
			if _, err := c.requireSharedResource(server, ws, "discover", entry.ToolName, auth.Viewer); err != nil {
				var denial core.Error
				if errors.As(err, &denial) && (denial.Kind == core.Forbidden || denial.Kind == core.NotFound) {
					return nil, invalid("server " + entry.ServerID + " is not available in this workspace")
				}
				return nil, err
			}
		}
		if entry.Mode != "allow" && entry.Mode != "deny" {
			return nil, invalid("mode must be 'allow' or 'deny'")
		}
		entries = append(entries, mcp.NewAllowlistEntry{ServerID: entry.ServerID, ToolName: entry.ToolName, Mode: entry.Mode})
	}
	if err := mcprepo.NewAllowlist(h.options.Store).ReplaceForWorkspace(c.r.Context(), ws, entries, c.a.EffectiveUser.ID); err != nil {
		return nil, err
	}
	return emptyStatus(204), nil
}
