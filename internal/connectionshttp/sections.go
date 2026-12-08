package connectionshttp

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"otto/internal/auth"
	"otto/internal/connectionsectionsrepo"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/sourceform"
	"strings"
	"unicode/utf8"
)

// NewSections borrows the existing concrete connection handler. Its real
// list_for service, resource ACL and legacy credential lock remain the SAME
// objects used by the connection routes; no second secret owner is constructed.
func NewSections(repo *connectionsectionsrepo.Repo, connections http.Handler) (http.Handler, error) {
	h, ok := connections.(*handler)
	if !ok || h == nil || repo == nil || h.o.Repo == nil || !repo.UsesStore(h.o.Repo.Pool()) || h.o.Resolve == nil || h.o.Policy == nil {
		return nil, errors.New("connection sections require actual same-state section repository and existing connection handler")
	}
	return &sectionsHandler{repo: repo, connections: h}, nil
}

type sectionsHandler struct {
	repo        *connectionsectionsrepo.Repo
	connections *handler
}
type SectionHTTPBinding struct{ Method, Pattern string }

var sectionBindings = []SectionHTTPBinding{{"GET", "/api/v1/workspaces/{id}/connection-sections"}, {"POST", "/api/v1/workspaces/{id}/connection-sections"}, {"POST", "/api/v1/workspaces/{id}/connection-sections/reorder"}, {"PATCH", "/api/v1/connection-sections/{id}"}, {"DELETE", "/api/v1/connection-sections/{id}"}, {"POST", "/api/v1/connection-sections/{id}/move"}}

func SectionsHTTPBindings() []SectionHTTPBinding {
	return append([]SectionHTTPBinding{}, sectionBindings...)
}
func sectionMatch(pattern, path string) (string, bool) {
	a, b := strings.Split(pattern, "/"), strings.Split(path, "/")
	if len(a) != len(b) {
		return "", false
	}
	id := ""
	for i, v := range a {
		if v == "{id}" {
			if b[i] == "" {
				return "", false
			}
			id = b[i]
		} else if v != b[i] {
			return "", false
		}
	}
	return id, true
}
func (h *sectionsHandler) Handles(r *http.Request) bool {
	for _, b := range sectionBindings {
		if _, ok := sectionMatch(b.Pattern, r.URL.EscapedPath()); ok {
			return true
		}
	}
	return false
}

type sectionsHeadWriter struct{ http.ResponseWriter }

func (w sectionsHeadWriter) Write(b []byte) (int, error) { return len(b), nil }
func (w sectionsHeadWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

var sectionUpsertSchema = httpjson.Schema{Name: "UpsertSectionReq", Fields: []httpjson.Field{{Name: "name", Kind: httpjson.String, Required: true}, {Name: "parent_id", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "scope", Kind: httpjson.String, Nullable: true, Default: true}}}
var sectionMoveSchema = httpjson.Schema{Name: "MoveSectionReq", Fields: []httpjson.Field{{Name: "parent_id", Kind: httpjson.String, Nullable: true, Default: true}}}
var sectionReorderSchema = httpjson.Schema{Name: "ReorderSectionsReq", Fields: []httpjson.Field{{Name: "ids", Kind: httpjson.Array, Required: true, Element: &httpjson.Field{Kind: httpjson.String}}}}

func (h *sectionsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = sectionsHeadWriter{w}
	}
	allow := []string{}
	for _, b := range sectionBindings {
		encoded, ok := sectionMatch(b.Pattern, r.URL.EscapedPath())
		if !ok {
			continue
		}
		allow = append(allow, b.Method)
		if b.Method == "GET" {
			allow = append(allow, "HEAD")
		}
		if r.Method != b.Method && !(r.Method == "HEAD" && b.Method == "GET") {
			continue
		}
		a, e := h.connections.o.Resolve(r)
		if e != nil {
			problem(w, r, e)
			return
		}
		if a.EffectiveUser.ID == "" {
			problem(w, r, core.Error{Kind: core.Unauthorized})
			return
		}
		if a.MCPOnly {
			problem(w, r, forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"))
			return
		}
		if a.Scope != nil {
			message := "share token is scoped to a single session"
			if a.Scope.OTPPending {
				message = "share requires email-OTP verification"
			}
			problem(w, r, forbidden(message))
			return
		}
		cap := "edit"
		if r.Method == "GET" {
			cap = "view"
		}
		if e = h.connections.o.Policy.Feature(r.Context(), a, cap); e != nil {
			problem(w, r, e)
			return
		}
		id, e := url.PathUnescape(encoded)
		if e != nil || !utf8.ValidString(id) {
			httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `id`")
			return
		}
		h.serve(w, r, a, b, id)
		return
	}
	if len(allow) > 0 {
		w.Header().Set("Allow", strings.Join(allow, ","))
		w.WriteHeader(405)
	} else {
		w.WriteHeader(404)
	}
}
func sectionScopeQuery(w http.ResponseWriter, r *http.Request) bool {
	seen := false
	for _, pair := range strings.Split(r.URL.RawQuery, "&") {
		if pair == "" {
			continue
		}
		key, _, _ := strings.Cut(pair, "=")
		if sourceform.DecodeComponent(key) != "scope" {
			continue
		}
		if seen {
			httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `scope`")
			return false
		}
		seen = true
	}
	return true
}
func (h *sectionsHandler) serve(w http.ResponseWriter, r *http.Request, a auth.Context, b SectionHTTPBinding, id string) {
	ctx := r.Context()
	p := h.connections.o.Policy
	switch b.Pattern {
	case "/api/v1/workspaces/{id}/connection-sections":
		if b.Method == "GET" {
			if !sectionScopeQuery(w, r) {
				return
			}
			if e := p.Workspace(ctx, a, id, auth.Viewer); e != nil {
				problem(w, r, e)
				return
			}
			rows, e := h.repo.ListAll(ctx)
			if e != nil {
				problem(w, r, e)
				return
			}
			if !a.EffectiveUser.IsRoot {
				connections, e := h.connections.list(ctx, a, id)
				if e != nil {
					problem(w, r, e)
					return
				}
				visible := map[string]bool{}
				for _, c := range connections {
					if c.SectionID != nil {
						visible[*c.SectionID] = true
					}
				}
				for _, s := range rows {
					if s.CreatedBy == a.EffectiveUser.ID {
						visible[s.ID] = true
					}
				}
				for {
					changed := false
					for _, s := range rows {
						if visible[s.ID] && s.ParentID != nil && !visible[*s.ParentID] {
							visible[*s.ParentID] = true
							changed = true
						}
					}
					if !changed {
						break
					}
				}
				filtered := []connectionsectionsrepo.Section{}
				for _, s := range rows {
					if visible[s.ID] {
						filtered = append(filtered, s)
					}
				}
				rows = filtered
			}
			write(w, r, 200, rows)
			return
		}
		fields, ok := httpjson.Decode(w, r, sectionUpsertSchema)
		if !ok {
			return
		}
		if e := p.Workspace(ctx, a, id, auth.Editor); e != nil {
			problem(w, r, e)
			return
		}
		name := strings.TrimSpace(*stringField(fields, "name"))
		if name == "" {
			problem(w, r, invalid("section name required"))
			return
		}
		scope := "connections"
		if raw := stringField(fields, "scope"); raw != nil {
			switch strings.TrimSpace(*raw) {
			case "", "connections":
			case "db":
				scope = "db"
			default:
				problem(w, r, invalid("unknown section scope"))
				return
			}
		}
		value, e := h.repo.Create(ctx, id, stringField(fields, "parent_id"), name, scope, a.EffectiveUser.ID)
		respond(w, r, value, e)
	case "/api/v1/workspaces/{id}/connection-sections/reorder":
		fields, ok := httpjson.Decode(w, r, sectionReorderSchema)
		if !ok {
			return
		}
		if e := p.Workspace(ctx, a, id, auth.Editor); e != nil {
			problem(w, r, e)
			return
		}
		var ids []string
		_ = json.Unmarshal(fields["ids"], &ids)
		if e := h.repo.Reorder(ctx, id, ids); e != nil {
			problem(w, r, e)
			return
		}
		w.WriteHeader(204)
	case "/api/v1/connection-sections/{id}":
		var fields map[string]json.RawMessage
		if b.Method == "PATCH" {
			var ok bool
			fields, ok = httpjson.Decode(w, r, sectionUpsertSchema)
			if !ok {
				return
			}
		}
		value, e := h.repo.Get(ctx, id)
		if e != nil {
			problem(w, r, e)
			return
		}
		if e = p.Workspace(ctx, a, value.WorkspaceID, auth.Editor); e != nil {
			problem(w, r, e)
			return
		}
		if b.Method == "DELETE" {
			if e = h.repo.Delete(ctx, id); e != nil {
				problem(w, r, e)
				return
			}
			w.WriteHeader(204)
			return
		}
		name := strings.TrimSpace(*stringField(fields, "name"))
		if name == "" {
			problem(w, r, invalid("section name required"))
			return
		}
		value, e = h.repo.Rename(ctx, id, name)
		respond(w, r, value, e)
	case "/api/v1/connection-sections/{id}/move":
		fields, ok := httpjson.Decode(w, r, sectionMoveSchema)
		if !ok {
			return
		}
		value, e := h.repo.Get(ctx, id)
		if e != nil {
			problem(w, r, e)
			return
		}
		if e = p.Workspace(ctx, a, value.WorkspaceID, auth.Editor); e != nil {
			problem(w, r, e)
			return
		}
		value, e = h.repo.Reparent(ctx, id, stringField(fields, "parent_id"))
		respond(w, r, value, e)
	}
}
