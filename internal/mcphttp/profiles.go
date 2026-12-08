package mcphttp

import (
	"encoding/json"
	"otto/internal/audit"
	"otto/internal/httpjson"
	"otto/internal/mcp"
	"otto/internal/mcp/outward"
	"otto/internal/mcp/profiles"
	"otto/internal/mcp/valuejson"
	"otto/internal/mcprepo"
	"reflect"
	"strings"
	"unicode/utf8"
)

type profileReq struct {
	Name         *string   `json:"name"`
	Description  *string   `json:"description"`
	AllTools     *bool     `json:"all_tools"`
	Groups       *[]string `json:"groups"`
	IncludeTools *[]string `json:"include_tools"`
	ExcludeTools *[]string `json:"exclude_tools"`
}

var profileSchema = httpjson.Schema{Name: "ProfileReq", Fields: []httpjson.Field{
	{Name: "name", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "description", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "all_tools", Kind: httpjson.Bool, Nullable: true, Default: true},
	{Name: "groups", Kind: httpjson.Array, Nullable: true, Default: true, Element: &httpjson.Field{Kind: httpjson.String}}, {Name: "include_tools", Kind: httpjson.Array, Nullable: true, Default: true, Element: &httpjson.Field{Kind: httpjson.String}}, {Name: "exclude_tools", Kind: httpjson.Array, Nullable: true, Default: true, Element: &httpjson.Field{Kind: httpjson.String}},
}}

func requireProfilePerson(c *call) error {
	if !human(c.a) {
		return forbidden("MCP profiles can only be changed by a person signed in to Otto — an agent session's or MCP credential cannot change which tools sessions see")
	}
	return nil
}
func profileFields(req profileReq, base mcp.ProfileFields) (mcp.ProfileFields, error) {
	if req.Name != nil {
		base.Name = strings.TrimSpace(*req.Name)
	}
	if base.Name == "" {
		return base, invalid("a profile needs a name")
	}
	if utf8.RuneCountInString(base.Name) > 60 {
		return base, invalid("a profile name is at most 60 characters")
	}
	if req.Groups != nil {
		base.Groups = *req.Groups
	}
	if req.IncludeTools != nil {
		base.IncludeTools = *req.IncludeTools
	}
	if req.ExcludeTools != nil {
		base.ExcludeTools = *req.ExcludeTools
	}
	groups, inc, exc, err := profiles.NormalizeFields(base.Groups, base.IncludeTools, base.ExcludeTools)
	if err != nil {
		return base, err
	}
	base.Groups, base.IncludeTools, base.ExcludeTools = groups, inc, exc
	if req.AllTools != nil {
		base.AllTools = *req.AllTools
	}
	if !base.AllTools && len(groups) == 0 && len(inc) == 0 {
		return base, invalid("a profile needs at least one tool group or tool")
	}
	if req.Description != nil {
		base.Description = strings.TrimSpace(*req.Description)
	}
	return base, nil
}
func groupsView() []any {
	catalog := outward.ToolNames()
	out := []any{}
	for _, group := range profiles.Groups() {
		tools := append([]string{}, group.Exact...)
		for _, tool := range catalog {
			key := profiles.Canonical(tool)
			member := profiles.GroupOf(key)
			if !contains(tools, key) && member != nil && member.ID == group.ID {
				tools = append(tools, key)
			}
		}
		prefixes := append([]string{}, group.Prefixes...)
		out = append(out, map[string]any{"id": group.ID, "label": group.Label, "description": group.Description, "prefixes": prefixes, "tools": tools})
	}
	return out
}
func (h *Handler) listProfiles(c *call) (any, error) {
	rows, err := mcprepo.NewProfiles(h.options.Store).List(c.r.Context())
	if err != nil {
		return nil, err
	}
	defaultID := mcprepo.FullProfileID
	for _, row := range rows {
		if row.IsDefault {
			defaultID = row.ID
			break
		}
	}
	return map[string]any{"profiles": rows, "groups": groupsView(), "default_id": defaultID}, nil
}
func (h *Handler) auditProfile(c *call, verb string, row mcp.ProfileRow) {
	raw, err := valuejson.Marshal(row)
	if err != nil {
		return
	}
	detail := json.RawMessage(raw)
	user := c.a.EffectiveUser.ID
	_, _ = audit.New(h.options.Store).Insert(c.r.Context(), audit.NewAuditEntry{UserID: &user, Action: "mcp.profile." + verb, Target: &row.ID, Detail: &detail})
}
func (h *Handler) createProfile(c *call) (any, error) {
	var req profileReq
	if err := decode(c, profileSchema, &req); err != nil {
		return nil, err
	}
	if err := requireProfilePerson(c); err != nil {
		return nil, err
	}
	fields, err := profileFields(req, mcp.ProfileFields{})
	if err != nil {
		return nil, err
	}
	user := c.a.EffectiveUser.ID
	row, err := mcprepo.NewProfiles(h.options.Store).Create(c.r.Context(), fields, &user)
	if err != nil {
		return nil, err
	}
	h.auditProfile(c, "create", row)
	return statusBody{status: 201, body: row}, nil
}
func (h *Handler) updateProfile(c *call) (any, error) {
	var req profileReq
	if err := decode(c, profileSchema, &req); err != nil {
		return nil, err
	}
	if err := requireProfilePerson(c); err != nil {
		return nil, err
	}
	repo := mcprepo.NewProfiles(h.options.Store)
	cur, err := repo.Get(c.r.Context(), c.params["id"])
	if err != nil {
		return nil, err
	}
	fields, err := profileFields(req, mcp.ProfileFields{Name: cur.Name, Description: cur.Description, AllTools: cur.AllTools, Groups: cur.Groups, IncludeTools: cur.IncludeTools, ExcludeTools: cur.ExcludeTools})
	if err != nil {
		return nil, err
	}
	row, err := repo.Update(c.r.Context(), cur.ID, fields)
	if err != nil {
		return nil, err
	}
	if !reflect.DeepEqual(cur, row) {
		h.auditProfile(c, "update", row)
	}
	return row, nil
}
func (h *Handler) deleteProfile(c *call) (any, error) {
	if err := requireProfilePerson(c); err != nil {
		return nil, err
	}
	row, err := mcprepo.NewProfiles(h.options.Store).Delete(c.r.Context(), c.params["id"])
	if err != nil {
		return nil, err
	}
	h.auditProfile(c, "delete", row)
	return emptyStatus(204), nil
}
func (h *Handler) defaultProfile(c *call) (any, error) {
	if err := requireProfilePerson(c); err != nil {
		return nil, err
	}
	row, err := mcprepo.NewProfiles(h.options.Store).SetDefault(c.r.Context(), c.params["id"])
	if err != nil {
		return nil, err
	}
	h.auditProfile(c, "default", row)
	return row, nil
}
