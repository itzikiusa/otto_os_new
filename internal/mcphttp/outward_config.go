package mcphttp

import (
	"context"
	"encoding/json"
	"otto/internal/audit"
	"otto/internal/httpjson"
	"otto/internal/mcp"
	"otto/internal/mcp/caller"
	"otto/internal/mcp/outward"
	"otto/internal/mcp/uibridge"
	"otto/internal/mcp/uicommands"
	"otto/internal/mcp/valuejson"
	"otto/internal/mcprepo"
	"otto/internal/orderedjson"
	"otto/internal/settings"
	"slices"
	"strings"
	"time"
)

func outObject(pairs ...any) *orderedjson.Object {
	v := orderedjson.New()
	for i := 0; i < len(pairs); i += 2 {
		v.Set(pairs[i].(string), pairs[i+1])
	}
	return v
}
func outPtr[T any](v T) *T { return &v }
func outSetting(ctx context.Context, repo *settings.SettingsRepo, key string) any {
	raw, err := repo.GetCached(ctx, key, 2*time.Second)
	if err != nil || raw == nil {
		return nil
	}
	v, _ := orderedjson.Decode(raw)
	return v
}
func outBool(ctx context.Context, repo *settings.SettingsRepo, key string, fallback bool) bool {
	if v, ok := outSetting(ctx, repo, key).(bool); ok {
		return v
	}
	return fallback
}
func outStrings(v any) *[]string {
	a, ok := v.([]any)
	if !ok {
		return nil
	}
	out := []string{}
	for _, v := range a {
		s, ok := v.(string)
		if !ok {
			return nil
		}
		out = append(out, s)
	}
	return &out
}
func (h *Handler) enabledOutward(ctx context.Context) []string {
	r := settings.New(h.options.Store)
	known := outStrings(outSetting(ctx, r, "mcp_otto_server_ui_tools_known"))
	var names []string
	if known != nil {
		names = *known
	}
	return outward.MergeEnabled(outStrings(outSetting(ctx, r, "mcp_otto_server_tools")), names, uicommands.ToolNames())
}
func (h *Handler) putOutward(ctx context.Context, key string, value any) error {
	raw, err := valuejson.Marshal(value)
	if err != nil {
		return err
	}
	return settings.New(h.options.Store).Put(ctx, key, raw)
}
func autoCall(tool string) mcp.AutoApproveCall {
	return mcp.AutoApproveCall{Tool: tool, Category: outward.ToolCategory(tool), Irreversible: outward.ToolIsIrreversible(tool)}
}
func coversOwnScope(r mcp.AutoApproveRule, tool string) bool {
	c := autoCall(tool)
	c.WorkspaceID = r.WorkspaceID
	c.SessionID = r.SessionID
	return mcp.AutoApproveCovers(r, c)
}
func activeCatalogToggle(r mcp.AutoApproveRule) bool {
	return r.Scope == "global" && r.TargetKind == "tool" && coversOwnScope(r, r.Target)
}
func ruleRef(r mcp.AutoApproveRule) any {
	return outObject("id", r.ID, "name", r.Name, "scope", r.Scope, "workspace_id", r.WorkspaceID, "session_id", r.SessionID, "target_kind", r.TargetKind, "target", r.Target)
}
func (h *Handler) exemptOutward(ctx context.Context) []string {
	rules, _ := mcprepo.NewAutoApprove(h.options.Store).List(ctx)
	out := []string{}
	for _, r := range rules {
		if activeCatalogToggle(r) && !slices.Contains(out, r.Target) {
			out = append(out, r.Target)
		}
	}
	return out
}
func (h *Handler) outwardStatus(c *call) (any, error) {
	r := settings.New(h.options.Store)
	on := h.enabledOutward(c.r.Context())
	exempt := h.exemptOutward(c.r.Context())
	rules, err := mcprepo.NewAutoApprove(h.options.Store).List(c.r.Context())
	if err != nil {
		return nil, err
	}
	tools := []any{}
	for _, spec := range outward.ToolSpecs() {
		name, _ := spec["name"].(string)
		short := strings.TrimPrefix(name, "otto.")
		badges := []any{}
		if outward.ToolIsDangerous(short) {
			for _, rule := range rules {
				if coversOwnScope(rule, short) {
					badges = append(badges, ruleRef(rule))
				}
			}
		}
		tools = append(tools, outObject("name", name, "description", spec["description"], "mutating", spec["mutating"], "category", spec["category"], "enabled", slices.Contains(on, short), "approval_exempt", slices.Contains(exempt, short), "irreversible", outward.ToolIsIrreversible(short), "auto_approved_by", badges))
	}
	prefix, err := h.outward.Auth.MCPTokenPrefix(c.r.Context(), c.a.EffectiveUser.ID)
	if err != nil {
		return nil, err
	}
	return outObject("enabled", outBool(c.r.Context(), r, "mcp_otto_server_enabled", false), "tools", tools, "has_token", prefix != nil, "token_prefix", prefix, "require_approval_dangerous", outBool(c.r.Context(), r, "mcp_require_approval_dangerous", true), "approval_exempt_tools", exempt), nil
}
func sourceMapQuery(raw string) map[string]string {
	q := map[string]string{}
	for _, pair := range strings.Split(raw, "&") {
		if pair == "" {
			continue
		}
		k, v, _ := strings.Cut(pair, "=")
		q[formDecode(k)] = formDecode(v)
	}
	return q
}
func (h *Handler) outwardEnabled(c *call) (any, error) {
	q := sourceMapQuery(c.r.URL.RawQuery)
	var raw *string
	if v, ok := q["profiles"]; ok {
		raw = &v
	}
	filter, err := h.resolveProfile(c.r.Context(), raw)
	if err != nil {
		return nil, err
	}
	on := h.enabledOutward(c.r.Context())
	names := []string{}
	for _, name := range outward.ToolNames() {
		if slices.Contains(on, strings.TrimPrefix(name, "otto.")) {
			names = append(names, name)
		}
	}
	granted := false
	if sid := caller.CallingSession(c.a); sid != nil {
		if s, err := h.outward.Sessions.Get(c.r.Context(), *sid); err == nil {
			meta, _ := orderedjson.Decode(s.Meta)
			state := uibridge.GrantState(meta)
			granted = state != nil && *state
		}
	}
	return outObject("enabled", names, "outward_enabled", outBool(c.r.Context(), settings.New(h.options.Store), "mcp_otto_server_enabled", false), "ui_granted", granted, "profile", filter), nil
}
func (h *Handler) outwardAudit(c *call, action string, target *string, detail any) {
	var raw *json.RawMessage
	if detail != nil {
		if bytes, err := valuejson.Marshal(detail); err == nil {
			v := json.RawMessage(bytes)
			raw = &v
		}
	}
	_, _ = audit.New(h.options.Store).Insert(c.r.Context(), audit.NewAuditEntry{UserID: &c.a.EffectiveUser.ID, Action: action, Target: target, Detail: raw})
}

var outwardConfigSchema = httpjson.Schema{Name: "OttoServerConfigReq", Fields: []httpjson.Field{
	{Name: "enabled", Kind: httpjson.Bool, Nullable: true, Default: true}, {Name: "tools", Kind: httpjson.Array, Nullable: true, Default: true, Element: &httpjson.Field{Kind: httpjson.String}},
	{Name: "approval_exempt_tools", Kind: httpjson.Array, Nullable: true, Default: true, Element: &httpjson.Field{Kind: httpjson.String}}, {Name: "rotate_token", Kind: httpjson.Bool, Default: true},
}}

func (h *Handler) outwardConfig(c *call) (any, error) {
	var req struct {
		Enabled *bool     `json:"enabled"`
		Tools   *[]string `json:"tools"`
		Exempt  *[]string `json:"approval_exempt_tools"`
		Rotate  bool      `json:"rotate_token"`
	}
	if err := decode(c, outwardConfigSchema, &req); err != nil {
		return nil, err
	}
	if req.Exempt != nil {
		if err := requireRuleHuman(c); err != nil {
			return nil, err
		}
	}
	var requested *[]string
	if req.Exempt != nil {
		v, err := outward.NormalizeExemptTools(*req.Exempt)
		if err != nil {
			return nil, err
		}
		requested = &v
		current := h.exemptOutward(c.r.Context())
		for _, tool := range v {
			if outward.ToolIsIrreversible(tool) && !slices.Contains(current, tool) {
				return nil, invalid("'" + tool + "' is irreversible — auto-approving it needs the second explicit toggle: POST /mcp/auto-approve with allow_irreversible: true")
			}
		}
	}
	if req.Enabled != nil {
		if err := h.putOutward(c.r.Context(), "mcp_otto_server_enabled", *req.Enabled); err != nil {
			return nil, err
		}
	}
	if req.Tools != nil {
		normalized := []string{}
		for _, tool := range *req.Tools {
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
		if err := h.putOutward(c.r.Context(), "mcp_otto_server_tools", normalized); err != nil {
			return nil, err
		}
		if err := h.putOutward(c.r.Context(), "mcp_otto_server_ui_tools_known", uicommands.ToolNames()); err != nil {
			return nil, err
		}
	}
	if requested != nil || req.Tools != nil {
		current := h.exemptOutward(c.r.Context())
		on := h.enabledOutward(c.r.Context())
		list := current
		if requested != nil {
			list = *requested
		}
		next := outward.PruneExemptTools(list, on)
		if err := h.syncOutwardToggles(c, next, on); err != nil {
			return nil, err
		}
		if !slices.Equal(next, current) {
			h.outwardAudit(c, "mcp.otto_server.approval_exempt", nil, outObject("from", current, "to", next))
		}
	}
	var minted *string
	if req.Rotate {
		if _, err := h.outward.Auth.RevokeMCPTokens(c.r.Context(), c.a.EffectiveUser.ID); err != nil {
			return nil, err
		}
		token, err := h.outward.Auth.IssueMCPToken(c.r.Context(), c.a.EffectiveUser.ID, outPtr("otto-mcp-server"))
		if err != nil {
			return nil, err
		}
		minted = &token
		h.outwardAudit(c, "mcp.otto_server.token_mint", nil, nil)
	}
	status, err := h.outwardStatus(c)
	if err != nil {
		return nil, err
	}
	if minted != nil {
		status.(*orderedjson.Object).Set("token", *minted)
	}
	return status, nil
}
func (h *Handler) syncOutwardToggles(c *call, next, on []string) error {
	repo := mcprepo.NewAutoApprove(h.options.Store)
	rules, err := repo.List(c.r.Context())
	if err != nil {
		return err
	}
	for _, r := range rules {
		if r.TargetKind != "tool" {
			continue
		}
		if !slices.Contains(on, r.Target) || (activeCatalogToggle(r) && !slices.Contains(next, r.Target)) {
			if err := repo.Delete(c.r.Context(), r.ID); err != nil {
				return err
			}
			h.outwardAudit(c, "mcp.auto_approve.delete", &r.ID, r)
		}
	}
	rules, err = repo.List(c.r.Context())
	if err != nil {
		return err
	}
	for _, tool := range next {
		var existing *mcp.AutoApproveRule
		for i := range rules {
			if rules[i].Scope == "global" && rules[i].TargetKind == "tool" && rules[i].Target == tool {
				existing = &rules[i]
				break
			}
		}
		if existing != nil {
			if existing.Enabled {
				continue
			}
			row, err := repo.Update(c.r.Context(), existing.ID, mcprepo.AutoApprovePatch{Enabled: outPtr(true)})
			if err != nil {
				return err
			}
			h.outwardAudit(c, "mcp.auto_approve.update", &row.ID, row)
		} else {
			row, err := repo.Create(c.r.Context(), mcp.NewAutoApproveRule{Name: "otto." + tool, Enabled: true, Scope: "global", TargetKind: "tool", Target: tool, AllowIrreversible: false, CreatedBy: c.a.EffectiveUser.ID})
			if err != nil {
				return err
			}
			h.outwardAudit(c, "mcp.auto_approve.create", &row.ID, row)
		}
	}
	return nil
}
