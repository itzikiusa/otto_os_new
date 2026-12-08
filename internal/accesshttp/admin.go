package accesshttp

import (
	"encoding/json"
	"net/http"
	"strings"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/httpjson"
)

func actor(a auth.Context) access.AccessActor {
	out := access.AccessActor{RealUserID: a.RealUser.ID}
	if a.RealUser.ID != a.EffectiveUser.ID {
		v := a.EffectiveUser.ID
		out.EffectiveUserID = &v
	}
	return out
}
func root(r *http.Request, a auth.Context) error {
	if !auth.RootAuthority(r.Context(), a.EffectiveUser) {
		return auth.RootRefusal(r.Context())
	}
	return nil
}
func human(a auth.Context) error {
	if a.ManagedSessionID != nil || a.MCPSessionID != nil || a.MCPOnly || a.Scope != nil {
		return forbidden("a person signed in to Otto must do this — an agent session's, MCP or share credential cannot")
	}
	return nil
}
func (h *Handler) admin(w http.ResponseWriter, r *http.Request, a auth.Context, pattern string, p map[string]string) {
	roles := strings.Contains(pattern, "/roles")
	write := r.Method != "GET" && r.Method != "HEAD"
	var values map[string]json.RawMessage
	if r.Method == "POST" || r.Method == "PUT" && !strings.Contains(pattern, "/members/") {
		fields := []httpjson.Field{{Name: "name", Kind: httpjson.String, Required: true}, {Name: "description", Kind: httpjson.String, Nullable: true}}
		if roles {
			fields = append(fields, httpjson.Field{Name: "kind", Kind: httpjson.Enum, Required: true, Variants: []string{"connection", "mcp_server", "aws_account", "k8s_cluster"}}, httpjson.Field{Name: "operations", Kind: httpjson.Array, Required: true, Element: &httpjson.Field{Kind: httpjson.String}}, httpjson.Field{Name: "grantable_operations", Kind: httpjson.Array, Default: true, Element: &httpjson.Field{Kind: httpjson.String}})
		}
		name := "GroupInput"
		if roles {
			name = "RoleInput"
		}
		var ok bool
		values, ok = httpjson.Decode(w, r, httpjson.Schema{Name: name, Fields: fields})
		if !ok {
			return
		}
	}
	if e := root(r, a); e != nil {
		problem(w, e)
		return
	}
	if write {
		if e := human(a); e != nil {
			problem(w, e)
			return
		}
	}
	ctx := r.Context()
	var out any
	var e error
	status := 200
	if strings.Contains(pattern, "/members/") {
		status = 204
		if r.Method == "PUT" {
			e = h.repo.AddGroupMember(ctx, p["id"], p["uid"], actor(a))
		} else {
			e = h.repo.RemoveGroupMember(ctx, p["id"], p["uid"], actor(a))
		}
	} else if strings.HasSuffix(pattern, "/members") {
		out, e = h.repo.GroupMembers(ctx, p["id"])
	} else if r.Method == "GET" || r.Method == "HEAD" {
		if roles {
			out, e = h.repo.ListRoles(ctx)
		} else {
			out, e = h.repo.ListGroups(ctx)
		}
	} else if r.Method == "DELETE" {
		status = 204
		if roles {
			e = h.repo.DeleteRole(ctx, p["id"], actor(a))
		} else {
			e = h.repo.DeleteGroup(ctx, p["id"], actor(a))
		}
	} else {
		name := *httpjson.StringField(values, "name")
		description := httpjson.StringField(values, "description")
		if roles {
			var kind access.ResourceKind
			var operations, grantable []string
			_ = json.Unmarshal(values["kind"], &kind)
			_ = json.Unmarshal(values["operations"], &operations)
			if raw, ok := values["grantable_operations"]; ok {
				_ = json.Unmarshal(raw, &grantable)
			}
			if r.Method == "POST" {
				out, e = h.repo.CreateRole(ctx, name, description, kind, operations, grantable, actor(a))
			} else {
				out, e = h.repo.UpdateRole(ctx, p["id"], name, description, kind, operations, grantable, actor(a))
			}
		} else if r.Method == "POST" {
			out, e = h.repo.CreateGroup(ctx, name, description, actor(a))
		} else {
			out, e = h.repo.UpdateGroup(ctx, p["id"], name, description, actor(a))
		}
	}
	if e != nil {
		problem(w, e)
		return
	}
	if status == 204 {
		w.WriteHeader(status)
	} else {
		respond(w, status, out)
	}
}
