package mcphttp

import (
	"encoding/json"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/httpjson"
	"otto/internal/mcp"
	"otto/internal/orderedjson"
)

// gatewayTools reads the discovered registry; listing does not initialize a
// downstream process or connect to every configured peer. One caller memo and
// each server's live policy serve all of that server's visibility decisions.
func (h *Handler) gatewayTools(c *call) (any, error) {
	q, err := query(c, "workspace_id")
	if err != nil {
		return nil, err
	}
	ws, ok := q["workspace_id"]
	if !ok {
		return nil, queryFailure(c, "missing field `workspace_id`")
	}
	if err := c.requireWS(ws, auth.Viewer); err != nil {
		return nil, err
	}
	if h.options.DisableInstalledMCP {
		return outObject("tools", []any{}), nil
	}
	servers, err := h.registry.ListForWorkspaceLibrary(c.r.Context(), ws)
	if err != nil {
		return nil, err
	}
	tools := []any{}
	advertised := map[string]struct{}{}
	memo := &mcp.CallerAccess{}
	for _, server := range servers {
		if !server.Enabled {
			continue
		}
		policy, err := h.resources.GetLivePolicy(c.r.Context(), access.MCPServer, server.ID)
		if err != nil {
			return nil, err
		}
		if !server.Managed && policy.Mode == access.Legacy {
			continue
		}
		allowed, err := h.authorizer.AllowedInWorkspace(c.r.Context(), memo, policy, server, c.a.EffectiveUser, ws, []mcp.ResourceCheck{{Operation: "discover"}})
		if err != nil {
			return nil, err
		}
		if !allowed[0] {
			continue
		}
		visible, err := h.authorizer.VisibleToolsInWorkspace(c.r.Context(), memo, policy, server, c.a.EffectiveUser, ws)
		if err != nil {
			return nil, err
		}
		for _, tool := range visible {
			if !tool.Enabled {
				continue
			}
			name := "mcp__" + server.Name + "__" + tool.Name
			// Stdio resolves the first visible exact alias. Advertise that same
			// destination once when different names produce the same alias.
			if _, exists := advertised[name]; exists {
				continue
			}
			advertised[name] = struct{}{}
			tools = append(tools, outObject("name", name, "server_id", server.ID, "server_name", server.Name, "tool", tool.Name, "description", tool.Description, "inputSchema", tool.InputSchema, "risk_label", tool.RiskLabel))
		}
	}
	return outObject("tools", tools), nil
}

var gatewayInvokeSchema = httpjson.Schema{Name: "GatewayInvokeReq", Fields: []httpjson.Field{{Name: "server_id", Kind: httpjson.String, Required: true}, {Name: "tool", Kind: httpjson.String, Required: true}, {Name: "arguments", Kind: httpjson.Value, Default: true}, {Name: "dry_run", Kind: httpjson.Bool, Default: true}, {Name: "workspace_id", Kind: httpjson.String, Required: true}, {Name: "session_id", Kind: httpjson.String, Nullable: true, Default: true}}}

func (h *Handler) gatewayInvoke(c *call) (any, error) {
	var req struct {
		ServerID    string          `json:"server_id"`
		Tool        string          `json:"tool"`
		Arguments   json.RawMessage `json:"arguments"`
		DryRun      bool            `json:"dry_run"`
		WorkspaceID string          `json:"workspace_id"`
		SessionID   *string         `json:"session_id"`
	}
	if err := decode(c, gatewayInvokeSchema, &req); err != nil {
		return nil, err
	}
	server, err := h.registry.Get(c.r.Context(), req.ServerID)
	if err != nil {
		return nil, err
	}
	if server.WorkspaceID != req.WorkspaceID {
		available, err := h.registry.IsAvailable(c.r.Context(), server.ID, req.WorkspaceID)
		if err != nil {
			return nil, err
		}
		if !available {
			return nil, forbidden("MCP workspace mismatch")
		}
	}
	policy, err := h.resources.GetLivePolicy(c.r.Context(), access.MCPServer, server.ID)
	if err != nil {
		return nil, err
	}
	role := auth.Viewer
	if policy.Mode == access.Legacy {
		role = auth.Editor
	}
	if err := c.requireWS(req.WorkspaceID, role); err != nil {
		return nil, err
	}
	if policy.Mode == access.Legacy {
		if err := h.grants.CheckGlobal(c.r.Context(), c.a.EffectiveUser, access.Mcp, access.Edit, "legacy MCP invocation requires edit"); err != nil {
			return nil, err
		}
	}
	allowed, err := h.authorizer.AllowedInWorkspace(c.r.Context(), &mcp.CallerAccess{}, policy, server, c.a.EffectiveUser,
		req.WorkspaceID, []mcp.ResourceCheck{{Operation: "invoke", Child: &req.Tool}})
	if err != nil {
		return nil, err
	}
	if !allowed[0] {
		return nil, forbidden("MCP tool access denied")
	}
	var args any
	if len(req.Arguments) > 0 {
		args, err = orderedjson.Decode(req.Arguments)
		if err != nil {
			return nil, err
		}
	}
	// Source intentionally ignores submitted session_id; credential/user authority
	// and workspace are server-established. It is not a caller-session binding.
	outcome, err := h.options.Service.Invoke(c.r.Context(), req.ServerID, req.Tool, args, mcp.InvokeContext{WorkspaceID: &req.WorkspaceID, DryRun: req.DryRun, CallerUserID: &c.a.EffectiveUser.ID, CallerKind: "gateway", Direction: "outbound"})
	if err != nil {
		return nil, err
	}
	if outcome.Decision == "pending_approval" {
		_, _ = h.outward.Events.Publish(events.Notice{Level: "warn", Title: "MCP approval needed", Body: "A governed MCP tool '" + req.Tool + "' is awaiting approval."})
	}
	return outcome, nil
}
