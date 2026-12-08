package workspacehttp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/serdejson"
	"otto/internal/workspaces"
)

var createSchema = httpjson.Schema{Name: "CreateWorkspaceReq", Fields: []httpjson.Field{{Name: "name", Kind: httpjson.String, Required: true}, {Name: "root_path", Kind: httpjson.String, Required: true}}}
var updateSchema = httpjson.Schema{Name: "UpdateWorkspaceReq", Fields: []httpjson.Field{{Name: "name", Kind: httpjson.String, Nullable: true}, {Name: "root_path", Kind: httpjson.String, Nullable: true}, {Name: "settings", Kind: httpjson.Value, Nullable: true}, {Name: "settings_patch", Kind: httpjson.Value, Nullable: true}, {Name: "archived", Kind: httpjson.Bool, Nullable: true}}}

func membersSchema() httpjson.Schema {
	member := httpjson.Schema{Name: "SetMemberEntry", Fields: []httpjson.Field{{Name: "user_id", Kind: httpjson.String, Required: true}, {Name: "role", Kind: httpjson.Enum, Required: true, Variants: []string{"viewer", "editor", "admin"}}}}
	return httpjson.Schema{Name: "SetMembersReq", Fields: []httpjson.Field{{Name: "members", Kind: httpjson.Array, Required: true, Element: &httpjson.Field{Kind: httpjson.Struct, Schema: &member}}}}
}

type route struct {
	pattern, allow, id                          string
	allowed, staticScratch, collection, members bool
}

func coreRoute(r *http.Request) route {
	path := r.URL.EscapedPath()
	if path == "/api/v1/workspaces" {
		return route{pattern: path, allow: "GET,HEAD,POST", allowed: r.Method == "GET" || r.Method == "HEAD" || r.Method == "POST", collection: true}
	}
	if path == "/api/v1/workspaces/scratch" {
		return route{pattern: path, allow: "GET,HEAD,PATCH,DELETE", allowed: r.Method == "GET" || r.Method == "HEAD" || r.Method == "PATCH" || r.Method == "DELETE", staticScratch: true, id: "scratch"}
	}
	tail, ok := strings.CutPrefix(path, "/api/v1/workspaces/")
	if !ok {
		return route{}
	}
	parts := strings.Split(tail, "/")
	if parts[0] == "" {
		return route{}
	}
	if len(parts) == 1 {
		return route{pattern: "/api/v1/workspaces/{id}", allow: "PATCH,DELETE", allowed: r.Method == "PATCH" || r.Method == "DELETE", id: parts[0]}
	}
	if len(parts) == 2 && parts[1] == "members" {
		return route{pattern: "/api/v1/workspaces/{id}/members", allow: "GET,HEAD,PUT", allowed: r.Method == "GET" || r.Method == "HEAD" || r.Method == "PUT", id: parts[0], members: true}
	}
	return route{}
}
func (h *handler) authenticate(w http.ResponseWriter, r *http.Request) (auth.Context, bool) {
	a, e := h.o.Resolve(r)
	if e != nil {
		problem(w, r, e)
		return a, false
	}
	if a.EffectiveUser.ID == "" {
		problem(w, r, core.Error{Kind: core.Unauthorized})
		return a, false
	}
	if a.MCPOnly {
		problem(w, r, forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"))
		return a, false
	}
	if a.Scope != nil {
		detail := "share token is scoped to a single session"
		if a.Scope.OTPPending {
			detail = "share requires email-OTP verification"
		}
		problem(w, r, forbidden(detail))
		return a, false
	}
	return a, true
}
func (h *handler) admit(w http.ResponseWriter, r *http.Request, pattern string) (auth.Context, bool) {
	a, ok := h.authenticate(w, r)
	if !ok {
		return a, false
	}
	if e := h.o.Policy.Authorize(r, a, pattern); e != nil {
		problem(w, r, e)
		return a, false
	}
	return a, true
}
func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	route := coreRoute(r)
	if route.pattern == "" {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
		return
	}
	if !route.allowed {
		w.Header().Set("Allow", route.allow)
		w.WriteHeader(405)
		return
	}
	a, ok := h.admit(w, r, route.pattern)
	if !ok {
		return
	}
	if route.collection {
		if r.Method == "POST" {
			h.create(w, r, a)
		} else {
			h.list(w, r, a)
		}
		return
	}
	id, ok := pathID(w, route.id)
	if !ok {
		return
	}
	if route.staticScratch {
		if r.Method == "PATCH" || r.Method == "DELETE" {
			problem(w, r, scratchError())
			return
		}
		v, e := h.o.Repo.Get(r.Context(), id)
		respond(w, r, v, e)
		return
	}
	if route.members {
		if r.Method == "PUT" {
			h.setMembers(w, r, a, id)
		} else {
			if e := h.o.Policy.Workspace(r.Context(), a, id, auth.Admin); e != nil {
				problem(w, r, e)
				return
			}
			v, e := h.o.Repo.Members(r.Context(), id)
			respond(w, r, v, e)
		}
		return
	}
	if r.Method == "PATCH" {
		h.update(w, r, a, id)
		return
	}
	if id == workspaces.ScratchWorkspaceID {
		problem(w, r, scratchError())
		return
	}
	if e := h.o.Policy.Workspace(r.Context(), a, id, auth.Admin); e != nil {
		problem(w, r, e)
		return
	}
	archived := true
	_, e := h.o.Repo.Update(r.Context(), id, nil, nil, nil, &archived)
	if e != nil {
		problem(w, r, e)
		return
	}
	w.WriteHeader(204)
}
func (h *handler) list(w http.ResponseWriter, r *http.Request, a auth.Context) {
	if !a.EffectiveUser.IsRoot {
		v, e := h.o.Repo.ListUserForUser(r.Context(), a.EffectiveUser.ID)
		respond(w, r, v, e)
		return
	}
	rows, e := h.o.Repo.ListUserAll(r.Context())
	if e != nil {
		problem(w, r, e)
		return
	}
	out := make([]workspaces.WorkspaceWithRole, 0, len(rows))
	for _, v := range rows {
		out = append(out, workspaces.WorkspaceWithRole{Workspace: v, MyRole: workspaces.Admin})
	}
	write(w, r, 200, out)
}
func (h *handler) create(w http.ResponseWriter, r *http.Request, a auth.Context) {
	fields, ok := httpjson.Decode(w, r, createSchema)
	if !ok {
		return
	}
	name := strings.TrimSpace(*httpjson.StringField(fields, "name"))
	root := strings.TrimSpace(*httpjson.StringField(fields, "root_path"))
	if name == "" {
		problem(w, r, invalid("workspace name must not be empty"))
		return
	}
	if root == "" {
		problem(w, r, invalid("workspace root_path must not be empty"))
		return
	}
	if strings.HasPrefix(root, "~") {
		if root != "~" && !strings.HasPrefix(root, "~/") {
			problem(w, r, invalid(fmt.Sprintf("unsupported home path %q: use ~/… or an absolute path", root)))
			return
		}
		if home, exists := h.o.Home(); exists {
			if root == "~" {
				root = home
			} else {
				root = strings.TrimRight(home, "/") + "/" + strings.TrimPrefix(root, "~/")
			}
		}
	}
	if e := os.MkdirAll(root, 0777); e != nil {
		problem(w, r, invalid("cannot create workspace directory: "+e.Error()))
		return
	}
	v, e := h.o.Repo.Create(r.Context(), name, root, a.EffectiveUser.ID)
	respond(w, r, v, e)
}
func (h *handler) update(w http.ResponseWriter, r *http.Request, a auth.Context, id string) {
	fields, ok := httpjson.Decode(w, r, updateSchema)
	if !ok {
		return
	}
	if id == workspaces.ScratchWorkspaceID {
		problem(w, r, scratchError())
		return
	}
	if e := h.o.Policy.Workspace(r.Context(), a, id, auth.Admin); e != nil {
		problem(w, r, e)
		return
	}
	settings, e := optionalValue(fields, "settings")
	if e != nil {
		problem(w, r, e)
		return
	}
	patch, e := optionalValue(fields, "settings_patch")
	if e != nil {
		problem(w, r, e)
		return
	}
	if patch != nil {
		if settings != nil {
			problem(w, r, invalid("settings and settings_patch are mutually exclusive"))
			return
		}
		if e = workspaces.ValidateSettingsPatch(*patch); e != nil {
			problem(w, r, e)
			return
		}
	}
	v, e := h.o.Repo.Update(r.Context(), id, httpjson.StringField(fields, "name"), httpjson.StringField(fields, "root_path"), settings, httpjson.BoolField(fields, "archived"))
	if e == nil && patch != nil {
		v, e = h.o.Repo.PatchSettings(r.Context(), id, *patch)
	}
	respond(w, r, v, e)
}
func (h *handler) setMembers(w http.ResponseWriter, r *http.Request, a auth.Context, id string) {
	fields, ok := httpjson.Decode(w, r, membersSchema())
	if !ok {
		return
	}
	if id == workspaces.ScratchWorkspaceID {
		problem(w, r, scratchError())
		return
	}
	if e := h.o.Policy.Workspace(r.Context(), a, id, auth.Admin); e != nil {
		problem(w, r, e)
		return
	}
	if _, e := h.o.Repo.Get(r.Context(), id); e != nil {
		problem(w, r, e)
		return
	}
	var entries []json.RawMessage
	if e := json.Unmarshal(fields["members"], &entries); e != nil {
		problem(w, r, e)
		return
	}
	members := make([]workspaces.SetMemberEntry, 0, len(entries))
	schema := membersSchema().Fields[0].Element.Schema
	for _, entry := range entries {
		m, parseErr := serdejson.Parse(entry, *schema)
		if parseErr != nil {
			problem(w, r, parseErr)
			return
		}
		roleName, e := serdejson.ParseEnum(m["role"], []string{"viewer", "editor", "admin"})
		if e != nil {
			problem(w, r, e)
			return
		}
		role, _ := workspaces.ParseRole(roleName)
		members = append(members, workspaces.SetMemberEntry{UserID: *httpjson.StringField(m, "user_id"), Role: role})
	}
	if e := h.o.Repo.ReplaceMembers(r.Context(), id, members); e != nil {
		problem(w, r, e)
		return
	}
	v, e := h.o.Repo.Members(r.Context(), id)
	respond(w, r, v, e)
}
func optionalValue(fields map[string]json.RawMessage, key string) (*any, error) {
	raw, ok := fields[key]
	if !ok || string(raw) == "null" {
		return nil, nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var value any
	if e := d.Decode(&value); e != nil {
		return nil, e
	}
	return &value, nil
}
func invalid(detail string) error { return core.Error{Kind: core.Invalid, Detail: detail} }
func scratchError() error {
	return core.Error{Kind: core.Conflict, Detail: "the scratch workspace is system-owned"}
}
func pathID(w http.ResponseWriter, raw string) (string, bool) {
	v, e := url.PathUnescape(raw)
	if e != nil || !utf8.ValidString(v) {
		httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `id`")
		return "", false
	}
	return v, true
}
func respond(w http.ResponseWriter, r *http.Request, v any, e error) {
	if e != nil {
		problem(w, r, e)
		return
	}
	write(w, r, 200, v)
}
func problem(w http.ResponseWriter, r *http.Request, e error) {
	status, p := core.AsProblem(e)
	write(w, r, status, p)
}
func write(w http.ResponseWriter, r *http.Request, status int, value any) {
	raw, e := json.Marshal(value)
	if e != nil {
		status = 500
		raw = []byte(`{"code":"internal","message":"internal: response serialization failed"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(raw)
	}
}
