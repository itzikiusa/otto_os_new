// Package accesshttp implements the source per-resource access HTTP boundary.
// It borrows repositories and host authority; it owns no database or task pool.
package accesshttp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"otto/internal/telemetryrequest"
	"strings"
	"unicode/utf8"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/state"
)

type PolicyValidator interface {
	ValidateAccessPolicy(context.Context, access.AccessPolicy, string) error
}
type Options struct {
	Store     *state.Store
	Resolve   func(*http.Request) (auth.Context, error)
	Guard     func(*http.Request, auth.Context, string) error
	Grants    *access.GrantsRepo
	DB        PolicyValidator
	RetireMCP func(context.Context, string, bool) error
}
type Handler struct {
	o         Options
	grants    *access.GrantsRepo
	repo      *access.ResourceAccessRepo
	resources *access.ResourceAccess
	roles     *access.RoleChecker
}
type route struct {
	pattern string
	methods []string
}

var routes = []route{
	{"/api/v1/access/groups", []string{"GET", "POST"}},
	{"/api/v1/access/groups/{id}", []string{"PUT", "DELETE"}},
	{"/api/v1/access/groups/{id}/members", []string{"GET"}},
	{"/api/v1/access/groups/{id}/members/{uid}", []string{"PUT", "DELETE"}},
	{"/api/v1/access/roles", []string{"GET", "POST"}},
	{"/api/v1/access/roles/{id}", []string{"PUT", "DELETE"}},
	{"/api/v1/access/{kind}/capabilities/batch", []string{"POST"}},
	{"/api/v1/access/{kind}/{id}/capabilities", []string{"GET"}},
	{"/api/v1/access/{kind}/{id}/capabilities/batch", []string{"POST"}},
	{"/api/v1/access/{kind}/{id}", []string{"GET", "PUT"}},
	{"/api/v1/access/{kind}/{id}/subjects", []string{"GET"}},
	{"/api/v1/access/{kind}/{id}/effective", []string{"GET"}},
	{"/api/v1/access/{kind}/{id}/preview", []string{"POST"}},
}

func New(o Options) (*Handler, error) {
	if o.Store == nil || o.Store.Reader == nil || o.Store.Writer == nil || o.Resolve == nil || o.Guard == nil {
		return nil, errors.New("resource access HTTP requires actual state, authentication and host credential guard")
	}
	g := o.Grants
	if g == nil {
		g = access.NewGrantsRepo(o.Store)
	}
	return &Handler{o, g, access.NewResourceAccessRepo(o.Store), access.NewResourceAccess(o.Store), access.NewRoleChecker(o.Store)}, nil
}
func match(pattern, path string) (map[string]string, bool) {
	want, got := strings.Split(pattern, "/"), strings.Split(path, "/")
	if len(want) != len(got) {
		return nil, false
	}
	params := map[string]string{}
	for i, s := range want {
		if strings.HasPrefix(s, "{") {
			if got[i] == "" {
				return nil, false
			}
			v, e := url.PathUnescape(got[i])
			if e != nil {
				return nil, false
			}
			key := strings.Trim(s, "{}")
			params[key] = v
			if !utf8.ValidString(v) && params["_path_error"] == "" {
				params["_path_error"] = "Invalid URL: Invalid UTF-8 in `" + key + "`"
			}
		} else if got[i] != s {
			return nil, false
		}
	}
	return params, true
}
func (h *Handler) Handles(r *http.Request) bool {
	for _, rt := range routes {
		if _, ok := match(rt.pattern, r.URL.EscapedPath()); ok {
			return true
		}
	}
	return false
}
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = headWriter{w}
	}
	for _, rt := range routes {
		params, ok := match(rt.pattern, r.URL.EscapedPath())
		if !ok {
			continue
		}
		telemetryrequest.SelectedRoute(r, rt.pattern)
		allow := []string{}
		accepted := false
		for _, method := range rt.methods {
			allow = append(allow, method)
			if method == "GET" {
				allow = append(allow, "HEAD")
			}
			if r.Method == method || r.Method == "HEAD" && method == "GET" {
				accepted = true
			}
		}
		if !accepted {
			w.Header().Set("Allow", strings.Join(allow, ","))
			w.WriteHeader(405)
			return
		}
		a, e := h.o.Resolve(r)
		if e != nil {
			problem(w, e)
			return
		}
		if a.EffectiveUser.ID == "" {
			problem(w, core.Error{Kind: core.Unauthorized})
			return
		}
		if a.MCPOnly {
			problem(w, forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"))
			return
		}
		isHuman := human(a) == nil
		read := r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS"
		*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !isHuman, RootWithheld: !isHuman && !read}))
		if e = h.o.Guard(r, a, strings.TrimPrefix(rt.pattern, "/api/v1")); e != nil {
			problem(w, e)
			return
		}
		if a.Scope != nil {
			detail := "share token is scoped to a single session"
			if a.Scope.OTPPending {
				detail = "share requires email-OTP verification"
			}
			problem(w, forbidden(detail))
			return
		}
		admin := strings.HasPrefix(rt.pattern, "/api/v1/access/groups") || strings.HasPrefix(rt.pattern, "/api/v1/access/roles")
		if admin {
			if e = h.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Users, access.Admin, "requires users:admin"); e != nil {
				problem(w, e)
				return
			}
		}
		if detail := params["_path_error"]; detail != "" {
			httpjson.Text(w, 400, detail)
			return
		}
		if admin {
			h.admin(w, r, a, rt.pattern, params)
			return
		}
		kind, valid := access.ParseResourceKind(params["kind"])
		if !valid {
			httpjson.Text(w, 400, "Invalid URL: unknown variant `"+params["kind"]+"`, expected one of `connection`, `mcp_server`, `aws_account`, `k8s_cluster`")
			return
		}
		switch {
		case rt.pattern == "/api/v1/access/{kind}/capabilities/batch":
			h.resourcesCapabilities(w, r, a, kind)
		case strings.HasSuffix(rt.pattern, "/batch"):
			h.capabilitiesBatch(w, r, a, kind, params["id"])
		case strings.HasSuffix(rt.pattern, "/capabilities"):
			h.capabilities(w, r, a, kind, params["id"])
		case strings.HasSuffix(rt.pattern, "/effective"):
			h.effective(w, r, a, kind, params["id"])
		case strings.HasSuffix(rt.pattern, "/subjects"):
			h.subjects(w, r, a, kind, params["id"])
		case strings.HasSuffix(rt.pattern, "/preview"):
			h.preview(w, r, a, kind, params["id"])
		case r.Method == "PUT":
			h.putPolicy(w, r, a, kind, params["id"])
		default:
			p, e := h.management(r.Context(), a.EffectiveUser, kind, params["id"])
			if e != nil {
				problem(w, e)
			} else {
				respond(w, 200, p)
			}
		}
		return
	}
	http.NotFound(w, r)
}

type headWriter struct{ http.ResponseWriter }

func (w headWriter) Write(b []byte) (int, error) { return len(b), nil }
func forbidden(s string) error                   { return core.Error{Kind: core.Forbidden, Detail: s} }
func problem(w http.ResponseWriter, e error) {
	status, body := core.AsProblem(e)
	respond(w, status, body)
}
func respond(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
