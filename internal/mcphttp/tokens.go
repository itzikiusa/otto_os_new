package mcphttp

import (
	"encoding/json"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/mcp/outward"
	"otto/internal/serdejson"
	"strings"
)

var tokenScopeSchema = httpjson.Schema{Name: "McpScope", Fields: []httpjson.Field{{Name: "tools", Kind: httpjson.Array, Nullable: true, Default: true, Element: &httpjson.Field{Kind: httpjson.String}}, {Name: "allow_writes", Kind: httpjson.Bool, Default: true}, {Name: "workspace_id", Kind: httpjson.String, Nullable: true, Default: true}}}
var createTokenSchema = httpjson.Schema{Name: "CreateMcpTokenReq", Fields: []httpjson.Field{{Name: "user_id", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "label", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "scope", Kind: httpjson.Struct, Nullable: true, Default: true, Schema: &tokenScopeSchema}}}

func (h *Handler) listOutwardTokens(c *call) (any, error) {
	rows, err := h.outward.Auth.ListMCPTokens(c.r.Context())
	if err != nil {
		return nil, err
	}
	return outObject("tokens", rows), nil
}
func (h *Handler) createOutwardToken(c *call) (any, error) {
	var req struct {
		UserID *string         `json:"user_id"`
		Label  *string         `json:"label"`
		Scope  json.RawMessage `json:"scope"`
	}
	if err := decode(c, createTokenSchema, &req); err != nil {
		return nil, err
	}
	owner := c.a.EffectiveUser.ID
	if req.UserID != nil {
		owner = *req.UserID
	}
	if owner != c.a.EffectiveUser.ID && !c.a.EffectiveUser.IsRoot {
		return nil, forbidden("only root may mint an MCP token owned by another user")
	}
	scope := auth.UnrestrictedMCPScope()
	if len(req.Scope) > 0 && string(req.Scope) != "null" {
		// The shared typed schema accepts Serde's positional struct representation,
		// too; convert captured fields rather than feed an array to auth's durable
		// object-only scope decoder. The HTTP extractor already validated each field.
		fields, parseErr := serdejson.Parse(req.Scope, tokenScopeSchema)
		if parseErr != nil {
			return nil, parseErr
		}
		raw, encodeErr := json.Marshal(fields)
		if encodeErr != nil {
			return nil, encodeErr
		}
		var wire struct {
			Tools       *[]string `json:"tools"`
			AllowWrites bool      `json:"allow_writes"`
			WorkspaceID *string   `json:"workspace_id"`
		}
		if err := json.Unmarshal(raw, &wire); err != nil {
			return nil, err
		}
		scope = auth.MCPScope{Tools: wire.Tools, AllowWrites: wire.AllowWrites, WorkspaceID: wire.WorkspaceID}
	}
	if scope.Tools != nil {
		normalized := []string{}
		for _, tool := range *scope.Tools {
			bare := strings.TrimPrefix(tool, "otto.")
			known := false
			for _, name := range outward.ToolNames() {
				if strings.TrimPrefix(name, "otto.") == bare {
					known = true
					break
				}
			}
			if !known {
				return nil, invalid("unknown otto tool '" + tool + "'")
			}
			normalized = append(normalized, bare)
		}
		scope.Tools = &normalized
	}
	if scope.WorkspaceID != nil && *scope.WorkspaceID == "" {
		scope.WorkspaceID = nil
	}
	token, info, err := h.outward.Auth.IssueMCPTokenWithScope(c.r.Context(), owner, req.Label, scope)
	if err != nil {
		return nil, err
	}
	h.outwardAudit(c, "mcp.token.create", &info.ID, outObject("owner", owner, "allow_writes", scope.AllowWrites))
	return outObject("token", token, "info", info), nil
}
func (h *Handler) revokeOutwardToken(c *call) (any, error) {
	id := c.params["id"]
	removed, err := h.outward.Auth.RevokeMCPTokenByID(c.r.Context(), id)
	if err != nil {
		return nil, err
	}
	if !removed {
		return nil, core.Error{Kind: core.NotFound, Detail: "mcp token not found"}
	}
	h.outwardAudit(c, "mcp.token.revoke", &id, nil)
	return emptyStatus(204), nil
}
func (h *Handler) rotateOutwardToken(c *call) (any, error) {
	// Source checks Admin in-handler for this extra route as well as owner/root.
	if err := h.grants.CheckGlobal(c.r.Context(), c.a.EffectiveUser, access.Mcp, access.Admin, "requires mcp:admin"); err != nil {
		return nil, err
	}
	id := c.params["id"]
	owner, err := h.outward.Auth.MCPTokenOwner(c.r.Context(), id)
	if err != nil {
		return nil, err
	}
	if owner == nil {
		return nil, core.Error{Kind: core.NotFound, Detail: "mcp token not found"}
	}
	if *owner != c.a.EffectiveUser.ID && !c.a.EffectiveUser.IsRoot {
		return nil, forbidden("only root may rotate an MCP token owned by another user")
	}
	row, err := h.outward.Auth.RotateMCPToken(c.r.Context(), id)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, core.Error{Kind: core.NotFound, Detail: "mcp token not found"}
	}
	h.outwardAudit(c, "mcp.token.rotate", &id, outObject("new_id", row.Info.ID))
	return outObject("token", row.Token, "info", row.Info, "revoked_id", id), nil
}
