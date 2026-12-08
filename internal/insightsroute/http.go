// Package insightsroute owns HTTP admission shared by the bundled and installed-preview editions.
package insightsroute

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
)

type Options struct {
	Store   *state.Store
	Resolve func(*http.Request) (auth.Context, error)
	Guard   func(*http.Request, auth.Context, string) error
	Serve   func(http.ResponseWriter, *http.Request, auth.Context, HTTPBinding, map[string]string)
}

type Handler struct {
	o      Options
	grants *access.GrantsRepo
}

func New(o Options) (*Handler, error) {
	if o.Store == nil || o.Resolve == nil || o.Guard == nil || o.Serve == nil {
		return nil, fmt.Errorf("insights HTTP requires actual state, authentication, guard and route implementation")
	}
	return &Handler{o, access.NewGrantsRepo(o.Store)}, nil
}

type HTTPBinding struct{ Method, Pattern string }

var bindings = []HTTPBinding{{"GET", "/api/v1/insights/config"}, {"PUT", "/api/v1/insights/config"}, {"GET", "/api/v1/insights/reports"}, {"GET", "/api/v1/insights/report"}, {"GET", "/api/v1/insights/report-status"}, {"POST", "/api/v1/insights/run"}, {"GET", "/api/v1/insights/runs/active"}, {"POST", "/api/v1/insights/runs/{id}/cancel"}}

func HTTPBindings() []HTTPBinding { return append([]HTTPBinding{}, bindings...) }
func match(pattern, path string) (map[string]string, bool) {
	want, got := strings.Split(pattern, "/"), strings.Split(path, "/")
	if len(want) != len(got) {
		return nil, false
	}
	out := map[string]string{}
	for i, v := range want {
		if strings.HasPrefix(v, "{") {
			if got[i] == "" {
				return nil, false
			}
			key := strings.Trim(v, "{}")
			decoded, e := url.PathUnescape(got[i])
			if e != nil {
				return nil, false
			}
			out[key] = decoded
			if !utf8.ValidString(decoded) {
				out["_path_error"] = "Invalid URL: Invalid UTF-8 in `" + key + "`"
			}
		} else if v != got[i] {
			return nil, false
		}
	}
	return out, true
}
func (h *Handler) Handles(r *http.Request) bool {
	for _, b := range bindings {
		if _, ok := match(b.Pattern, r.URL.EscapedPath()); ok {
			return true
		}
	}
	return false
}

type headWriter struct{ http.ResponseWriter }

func (w headWriter) Write(b []byte) (int, error) { return len(b), nil }
func (w headWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func SendJSON(w http.ResponseWriter, r *http.Request, status int, v any) {
	b, e := orderedjson.Marshal(v)
	if e != nil {
		status = 500
		b = []byte(`{"code":"internal","message":"internal: JSON encoding failed"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(b)
	}
}
func Problem(w http.ResponseWriter, r *http.Request, e error) {
	status, p := core.AsProblem(e)
	SendJSON(w, r, status, p)
}
func (h *Handler) authorize(r *http.Request, b HTTPBinding) (auth.Context, error) {
	a, e := h.o.Resolve(r)
	if e != nil {
		return a, e
	}
	if a.EffectiveUser.ID == "" {
		return a, core.Error{Kind: core.Unauthorized}
	}
	if a.MCPOnly {
		return a, core.Error{Kind: core.Forbidden, Detail: "mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"}
	}
	read := r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS"
	human := a.ManagedSessionID == nil && a.MCPSessionID == nil && a.Scope == nil && !a.MCPOnly
	*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !read}))
	if e := h.o.Guard(r, a, b.Pattern); e != nil {
		return a, e
	}
	if a.Scope != nil {
		message := "share token is scoped to a single session"
		if a.Scope.OTPPending {
			message = "share requires email-OTP verification"
		}
		return a, core.Error{Kind: core.Forbidden, Detail: message}
	}
	need := access.View
	if b.Method == "PUT" {
		need = access.Admin
	} else if b.Method == "POST" {
		need = access.Edit
	}
	return a, h.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Insights, need, "requires insights:"+need.String())
}
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = headWriter{w}
	}
	allow := []string{}
	for _, b := range bindings {
		params, ok := match(b.Pattern, r.URL.EscapedPath())
		if !ok {
			continue
		}
		telemetryrequest.SelectedRoute(r, b.Pattern)
		allow = append(allow, b.Method)
		if b.Method == "GET" {
			allow = append(allow, "HEAD")
		}
		if b.Method != r.Method && !(r.Method == "HEAD" && b.Method == "GET") {
			continue
		}
		a, e := h.authorize(r, b)
		if e != nil {
			Problem(w, r, e)
			return
		}
		if params["_path_error"] != "" {
			httpjson.Text(w, 400, params["_path_error"])
			return
		}
		h.o.Serve(w, r, a, b, params)
		return
	}
	if len(allow) > 0 {
		w.Header().Set("Allow", strings.Join(allow, ","))
		w.WriteHeader(405)
	} else {
		w.WriteHeader(404)
	}
}
func RequireRoot(r *http.Request, a auth.Context) error {
	if !auth.RootAuthority(r.Context(), a.EffectiveUser) {
		return auth.RootRefusal(r.Context())
	}
	return nil
}
