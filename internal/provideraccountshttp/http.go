// Package provideraccountshttp preserves the source feature-exempt subscription
// account routes. Authentication/managed/share admission precede extraction;
// create/login impersonation checks belong to the service after JSON extraction.
package provideraccountshttp

import (
	"errors"
	"net/http"
	"net/url"
	"otto/internal/telemetryrequest"
	"strconv"
	"strings"
	"unicode/utf8"

	"otto/internal/accountsrepo"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/provideraccountservice"
)

type Options struct {
	Service *provideraccountservice.Service
	Resolve func(*http.Request) (auth.Context, error)
	Guard   func(*http.Request, auth.Context) error
}
type Handler struct{ o Options }

func New(o Options) (*Handler, error) {
	if o.Service == nil || o.Resolve == nil || o.Guard == nil {
		return nil, errors.New("provider accounts HTTP requires actual service, authentication and request guard")
	}
	return &Handler{o}, nil
}

type route struct {
	action, id, allow string
	allowed           bool
	template          string
}

func lookup(r *http.Request) route {
	path := r.URL.EscapedPath()
	read := r.Method == "GET" || r.Method == "HEAD"
	if path == "/api/v1/auth/provider-accounts" {
		return route{"accounts", "", "GET,HEAD,POST", read || r.Method == "POST", "/api/v1/auth/provider-accounts"}
	}
	tail, ok := strings.CutPrefix(path, "/api/v1/auth/provider-accounts/")
	if !ok {
		return route{}
	}
	parts := strings.Split(tail, "/")
	if len(parts) != 2 || parts[0] == "" {
		return route{}
	}
	switch parts[1] {
	case "login":
		return route{"login", parts[0], "POST", r.Method == "POST", "/api/v1/auth/provider-accounts/{id}/login"}
	case "status":
		return route{"status", parts[0], "GET,HEAD", read, "/api/v1/auth/provider-accounts/{id}/status"}
	}
	return route{}
}
func (h *Handler) Handles(r *http.Request) bool { return lookup(r).action != "" }
func write(w http.ResponseWriter, r *http.Request, status int, v any) {
	raw, err := orderedjson.Marshal(v)
	if err != nil {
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
func problem(w http.ResponseWriter, r *http.Request, err error) {
	status, p := core.AsProblem(err)
	write(w, r, status, p)
}

type headWriter struct{ http.ResponseWriter }

func (w headWriter) Write(raw []byte) (int, error) { return len(raw), nil }
func (w headWriter) Unwrap() http.ResponseWriter   { return w.ResponseWriter }
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = headWriter{w}
	}
	route := lookup(r)
	if route.action == "" {
		w.WriteHeader(404)
		return
	}
	telemetryrequest.SelectedRoute(r, route.template)
	if !route.allowed {
		w.Header().Set("Allow", route.allow)
		w.WriteHeader(405)
		return
	}
	a, err := h.o.Resolve(r)
	if err != nil {
		problem(w, r, err)
		return
	}
	if a.MCPOnly {
		problem(w, r, core.Error{Kind: core.Forbidden, Detail: "mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"})
		return
	}
	human := a.ManagedSessionID == nil && a.MCPSessionID == nil && !a.MCPOnly && a.Scope == nil
	read := r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS"
	r = r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !read}))
	if err = h.o.Guard(r, a); err != nil {
		problem(w, r, err)
		return
	}
	if a.Scope != nil {
		message := "share token is scoped to a single session"
		if a.Scope.OTPPending {
			message = "share requires email-OTP verification"
		}
		problem(w, r, core.Error{Kind: core.Forbidden, Detail: message})
		return
	}
	// Source policy.rs exempts these personal owner-scoped routes from features.
	id := route.id
	if id != "" {
		id, err = url.PathUnescape(id)
		if err != nil || !utf8.ValidString(id) {
			httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `id`")
			return
		}
	}
	var result any
	switch route.action {
	case "accounts":
		if r.Method != "POST" {
			result, err = h.o.Service.List(r.Context(), a)
			break
		}
		fields, ok := httpjson.Decode(w, r, accountsrepo.CreateProviderAccountSchema())
		if !ok {
			return
		}
		result, err = h.o.Service.Create(r.Context(), a, accountsrepo.CreateProviderAccount{Provider: *httpjson.StringField(fields, "provider"), Label: *httpjson.StringField(fields, "label")})
	case "login":
		fields, ok := httpjson.Decode(w, r, accountsrepo.LoginProviderAccountSchema())
		if !ok {
			return
		}
		result, err = h.o.Service.Login(r.Context(), a, id, accountsrepo.LoginProviderAccount{WorkspaceID: *httpjson.StringField(fields, "workspace_id")})
	case "status":
		result, err = h.o.Service.Status(r.Context(), a, id)
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	write(w, r, 200, result)
}
