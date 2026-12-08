// Package missionhttp preserves the separate Agents-governed Mission surface.
package missionhttp

import (
	"errors"
	"net/http"
	"net/url"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/mission"
	"otto/internal/orderedjson"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Options struct {
	Service *mission.Service
	Store   *state.Store
	Resolve func(*http.Request) (auth.Context, error)
	Guard   func(*http.Request, auth.Context, string) error
}
type Handler struct {
	o     Options
	roles *access.RoleChecker
}

func New(o Options) (*Handler, error) {
	if o.Service == nil || !o.Service.UsesStore(o.Store) || o.Resolve == nil || o.Guard == nil {
		return nil, errors.New("mission HTTP requires actual shared service/state/auth/guard")
	}
	return &Handler{o, access.NewRoleChecker(o.Store)}, nil
}

type route struct{ pattern, methods string }

var routes = []route{{"/api/v1/workspaces/{id}/mission", "GET,HEAD"}, {"/api/v1/workspaces/{id}/mission/views", "GET,HEAD,POST"}, {"/api/v1/mission-views/{id}", "DELETE"}}

func match(pattern, path string) (string, bool) {
	a, b := strings.Split(pattern, "/"), strings.Split(path, "/")
	if len(a) != len(b) {
		return "", false
	}
	id := ""
	for i, x := range a {
		if x == "{id}" {
			if b[i] == "" {
				return "", false
			}
			id = b[i]
		} else if x != b[i] {
			return "", false
		}
	}
	return id, true
}
func Handles(path string) bool {
	for _, r := range routes {
		if _, ok := match(r.pattern, path); ok {
			return true
		}
	}
	return false
}
func write(w http.ResponseWriter, r *http.Request, status int, v any) {
	raw, e := orderedjson.Marshal(v)
	if e != nil {
		http.Error(w, "serialize mission response", 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(raw)
	}
}
func problem(w http.ResponseWriter, r *http.Request, e error) {
	s, p := core.AsProblem(e)
	write(w, r, s, p)
}

type headWriter struct{ http.ResponseWriter }

func (w headWriter) Write(b []byte) (int, error) { return len(b), nil }
func (w headWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = headWriter{w}
	}
	var rt route
	id := ""
	for _, x := range routes {
		if v, ok := match(x.pattern, r.URL.EscapedPath()); ok {
			rt = x
			id = v
			break
		}
	}
	if rt.pattern == "" {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
		return
	}
	telemetryrequest.SelectedRoute(r, rt.pattern)
	a, e := h.o.Resolve(r)
	if e != nil {
		problem(w, r, e)
		return
	}
	if a.EffectiveUser.ID == "" {
		problem(w, r, core.Error{Kind: core.Unauthorized})
		return
	}
	if e = h.o.Guard(r, a, rt.pattern); e != nil {
		problem(w, r, e)
		return
	}
	allowed := false
	for _, m := range strings.Split(rt.methods, ",") {
		allowed = allowed || m == r.Method
	}
	if !allowed {
		w.Header().Set("Allow", rt.methods)
		w.WriteHeader(405)
		return
	}
	id, e = url.PathUnescape(id)
	if e != nil || !utf8.ValidString(id) {
		httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `id`")
		return
	}
	if r.Method == "DELETE" {
		v, e := h.o.Service.GetSaved(r.Context(), id)
		if e != nil {
			problem(w, r, e)
			return
		}
		if v.UserID != a.EffectiveUser.ID && !a.EffectiveUser.IsRoot {
			problem(w, r, core.Error{Kind: core.Forbidden, Detail: "not your saved view"})
			return
		}
		if e = h.roles.Check(r.Context(), a.EffectiveUser, v.WorkspaceID, auth.Viewer); e != nil {
			problem(w, r, e)
			return
		}
		if e = h.o.Service.DeleteSaved(r.Context(), id); e != nil {
			problem(w, r, e)
			return
		}
		w.WriteHeader(204)
		return
	}
	if r.Method == "POST" {
		fields, ok := httpjson.Decode(w, r, httpjson.Schema{Name: "NewSavedView", Fields: []httpjson.Field{{Name: "name", Kind: httpjson.String, Required: true}, {Name: "filter", Kind: httpjson.Value, Default: true, Nullable: true}}})
		if !ok {
			return
		}
		if e = h.roles.Check(r.Context(), a.EffectiveUser, id, auth.Editor); e != nil {
			problem(w, r, e)
			return
		}
		name := *httpjson.StringField(fields, "name")
		if strings.TrimSpace(name) == "" {
			problem(w, r, core.Error{Kind: core.Invalid, Detail: "view name is required"})
			return
		}
		var filter any
		if raw, ok := fields["filter"]; ok {
			filter, e = orderedjson.Decode(raw)
			if e != nil {
				problem(w, r, e)
				return
			}
		}
		v, e := h.o.Service.CreateSaved(r.Context(), id, a.EffectiveUser.ID, name, filter)
		if e != nil {
			problem(w, r, e)
			return
		}
		write(w, r, 201, v)
		return
	}
	if e = h.roles.Check(r.Context(), a.EffectiveUser, id, auth.Viewer); e != nil {
		problem(w, r, e)
		return
	}
	if strings.HasSuffix(rt.pattern, "/views") {
		v, e := h.o.Service.ListSaved(r.Context(), id, a.EffectiveUser.ID)
		if e != nil {
			problem(w, r, e)
			return
		}
		write(w, r, 200, v)
		return
	}
	v, e := h.o.Service.View(r.Context(), id)
	if e != nil {
		problem(w, r, e)
		return
	}
	write(w, r, 200, v)
}
