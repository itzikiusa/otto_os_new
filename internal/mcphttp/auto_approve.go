package mcphttp

import (
	"otto/internal/httpjson"
	"otto/internal/mcp"
	"otto/internal/mcp/caller"
	"otto/internal/mcp/ottoserver"
	"otto/internal/mcp/outward"
	"otto/internal/mcp/valuejson"
	"otto/internal/mcprepo"
	"otto/internal/orderedjson"
	"otto/internal/workspaces"
	"reflect"
	"strings"
)

func requireRuleHuman(c *call) error {
	if caller.IsHuman(c.a) {
		return nil
	}
	return forbidden("auto-approve rules can only be changed by a person signed in to Otto — an agent session's or MCP credential cannot approve its own calls")
}
func trimOptional(v *string) *string {
	if v == nil {
		return nil
	}
	text := strings.TrimSpace(*v)
	if text == "" {
		return nil
	}
	return &text
}
func (h *Handler) ruleView(c *call, row mcp.AutoApproveRule) any {
	raw, _ := valuejson.Marshal(row)
	value, err := orderedjson.Decode(raw)
	if err != nil {
		value = orderedjson.New()
	}
	obj := value.(*orderedjson.Object)
	if row.WorkspaceID != nil {
		if ws, err := workspaces.New(h.options.Store).Get(c.r.Context(), *row.WorkspaceID); err == nil {
			obj.Set("workspace_name", ws.Name)
		}
	}
	if row.SessionID != nil {
		if s, err := h.outward.Sessions.Get(c.r.Context(), *row.SessionID); err == nil {
			obj.Set("session_title", s.Title)
			obj.Set("workspace_id_of_session", s.WorkspaceID)
		}
	}
	obj.Set("irreversible", row.TargetKind == "tool" && outward.ToolIsIrreversible(row.Target))
	return obj
}
func (h *Handler) listAutoRules(c *call) (any, error) {
	rules, err := mcprepo.NewAutoApprove(h.options.Store).List(c.r.Context())
	if err != nil {
		return nil, err
	}
	views := []any{}
	for _, r := range rules {
		views = append(views, h.ruleView(c, r))
	}
	categories := []any{}
	for _, category := range outward.MutatingCategories() {
		tools := []any{}
		for _, tool := range category.Tools {
			tools = append(tools, outObject("name", "otto."+tool, "irreversible", outward.ToolIsIrreversible(tool)))
		}
		categories = append(categories, outObject("category", category.Category, "tools", tools))
	}
	return outObject("rules", views, "categories", categories), nil
}

var createAutoSchema = httpjson.Schema{Name: "CreateAutoApproveReq", Fields: []httpjson.Field{
	{Name: "name", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "enabled", Kind: httpjson.Bool, Default: true}, {Name: "scope", Kind: httpjson.String, Required: true}, {Name: "workspace_id", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "session_id", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "target_kind", Kind: httpjson.String, Required: true}, {Name: "target", Kind: httpjson.String, Required: true}, {Name: "allow_irreversible", Kind: httpjson.Bool, Default: true}, {Name: "note", Kind: httpjson.String, Nullable: true, Default: true},
}}
var updateAutoSchema = httpjson.Schema{Name: "UpdateAutoApproveReq", Fields: []httpjson.Field{{Name: "name", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "enabled", Kind: httpjson.Bool, Nullable: true, Default: true}, {Name: "allow_irreversible", Kind: httpjson.Bool, Nullable: true, Default: true}, {Name: "note", Kind: httpjson.String, Nullable: true, Default: true}}}

func workspaceRuleCanApply(kind, target string) error {
	never := false
	if kind == "tool" {
		never = ottoserver.WorkspaceRulesNeverApply(target)
	} else {
		for _, c := range outward.MutatingCategories() {
			if c.Category != target {
				continue
			}
			never = true
			for _, tool := range c.Tools {
				if !ottoserver.WorkspaceRulesNeverApply(tool) {
					never = false
					break
				}
			}
			break
		}
	}
	if never {
		return invalid("'" + target + "' does not act inside one workspace (a global library, a global row, or a target Otto cannot place in a workspace) — a workspace rule would never apply; use a global or session rule")
	}
	return nil
}
func (h *Handler) createAutoRule(c *call) (any, error) {
	req := struct {
		Name         *string `json:"name"`
		Enabled      bool    `json:"enabled"`
		Scope        string  `json:"scope"`
		WorkspaceID  *string `json:"workspace_id"`
		SessionID    *string `json:"session_id"`
		TargetKind   string  `json:"target_kind"`
		Target       string  `json:"target"`
		Irreversible bool    `json:"allow_irreversible"`
		Note         *string `json:"note"`
	}{Enabled: true}
	if err := decode(c, createAutoSchema, &req); err != nil {
		return nil, err
	}
	if err := requireRuleHuman(c); err != nil {
		return nil, err
	}
	target, irreversible, err := outward.ValidateAutoApproveTarget(req.TargetKind, req.Target, req.Irreversible)
	if err != nil {
		return nil, err
	}
	ws, sid := trimOptional(req.WorkspaceID), trimOptional(req.SessionID)
	switch req.Scope {
	case "global":
		if ws != nil || sid != nil {
			return nil, invalid("a global rule takes neither workspace_id nor session_id")
		}
	case "workspace":
		if ws == nil {
			return nil, invalid("scope 'workspace' needs workspace_id")
		}
		if sid != nil {
			return nil, invalid("a workspace rule takes no session_id")
		}
		if _, err := workspaces.New(h.options.Store).Get(c.r.Context(), *ws); err != nil {
			return nil, err
		}
		if err := workspaceRuleCanApply(req.TargetKind, target); err != nil {
			return nil, err
		}
	case "session":
		if sid == nil {
			return nil, invalid("scope 'session' needs session_id")
		}
		if ws != nil {
			return nil, invalid("a session rule takes no workspace_id")
		}
		if _, err := h.outward.Sessions.Get(c.r.Context(), *sid); err != nil {
			return nil, err
		}
	default:
		return nil, invalid("scope must be 'global', 'workspace' or 'session', not '" + req.Scope + "'")
	}
	name := trimOptional(req.Name)
	if name == nil {
		what := "otto." + target
		if req.TargetKind == "category" {
			what = target + " writes"
		}
		where := "everywhere"
		if req.Scope == "workspace" {
			where = "this workspace"
		} else if req.Scope == "session" {
			where = "one session"
		}
		name = outPtr(what + " — " + where)
	}
	row, err := mcprepo.NewAutoApprove(h.options.Store).Create(c.r.Context(), mcp.NewAutoApproveRule{Name: *name, Enabled: req.Enabled, Scope: req.Scope, WorkspaceID: ws, SessionID: sid, TargetKind: req.TargetKind, Target: target, AllowIrreversible: irreversible, Note: trimOptional(req.Note), CreatedBy: c.a.EffectiveUser.ID})
	if err != nil {
		return nil, err
	}
	h.outwardAudit(c, "mcp.auto_approve.create", &row.ID, row)
	return statusBody{status: 201, body: h.ruleView(c, row)}, nil
}
func (h *Handler) updateAutoRule(c *call) (any, error) {
	var req struct {
		Name         *string `json:"name"`
		Enabled      *bool   `json:"enabled"`
		Irreversible *bool   `json:"allow_irreversible"`
		Note         *string `json:"note"`
	}
	if err := decode(c, updateAutoSchema, &req); err != nil {
		return nil, err
	}
	if err := requireRuleHuman(c); err != nil {
		return nil, err
	}
	repo := mcprepo.NewAutoApprove(h.options.Store)
	cur, err := repo.Get(c.r.Context(), c.params["id"])
	if err != nil {
		return nil, err
	}
	if req.Irreversible != nil && *req.Irreversible {
		if cur.TargetKind == "category" {
			return nil, invalid("a category rule never covers irreversible tools")
		}
		if !outward.ToolIsIrreversible(cur.Target) {
			req.Irreversible = outPtr(false)
		}
	}
	if req.Name != nil {
		n := strings.TrimSpace(*req.Name)
		if n == "" {
			return nil, invalid("name must not be empty")
		}
		req.Name = &n
	}
	row, err := repo.Update(c.r.Context(), cur.ID, mcprepo.AutoApprovePatch{Name: req.Name, Enabled: req.Enabled, AllowIrreversible: req.Irreversible, Note: req.Note})
	if err != nil {
		return nil, err
	}
	if !reflect.DeepEqual(row, cur) {
		h.outwardAudit(c, "mcp.auto_approve.update", &row.ID, row)
	}
	return h.ruleView(c, row), nil
}
func (h *Handler) deleteAutoRule(c *call) (any, error) {
	if err := requireRuleHuman(c); err != nil {
		return nil, err
	}
	repo := mcprepo.NewAutoApprove(h.options.Store)
	row, err := repo.Get(c.r.Context(), c.params["id"])
	if err != nil {
		return nil, err
	}
	if err := repo.Delete(c.r.Context(), row.ID); err != nil {
		return nil, err
	}
	h.outwardAudit(c, "mcp.auto_approve.delete", &row.ID, row)
	return emptyStatus(204), nil
}
