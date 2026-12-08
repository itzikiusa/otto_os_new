package channelshttp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/channels"
	"otto/internal/channelsrepo"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Options struct {
	Lifecycle     context.Context
	Store         *state.Store
	Secrets       secrets.SecretStore
	Roles         access.WorkspaceRoleChecker
	Transports    *channels.Transports
	Health        *channels.ListenerHealth
	Directory     *channels.SlackDirectoryClient
	Home, LoomEnv *string
	Resolve       func(*http.Request) (auth.Context, error)
	Guard         func(*http.Request, auth.Context, string) error
}
type Handler struct {
	o      Options
	repo   *channelsrepo.IntegrationsRepo
	grants *access.GrantsRepo
	*requestLifetime
}

func nilDependency(v any) bool {
	if v == nil {
		return true
	}
	r := reflect.ValueOf(v)
	switch r.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Func, reflect.Map, reflect.Slice, reflect.Chan:
		return r.IsNil()
	}
	return false
}
func New(o Options) (*Handler, error) {
	if o.Lifecycle == nil || o.Store == nil || o.Store.Reader == nil || o.Store.Writer == nil || nilDependency(o.Secrets) || nilDependency(o.Roles) || !o.Transports.Ready() || o.Resolve == nil || o.Guard == nil {
		return nil, errors.New("channelshttp requires lifecycle, actual state, shared secrets, roles, transports, authentication and guard")
	}
	if e := o.Lifecycle.Err(); e != nil {
		return nil, e
	}
	if o.Health == nil {
		o.Health = channels.DefaultListenerHealth()
	}
	if o.Directory == nil {
		o.Directory = channels.NewSlackDirectoryClient(channels.SlackDirectoryOptions{})
	}
	for _, p := range []**string{&o.Home, &o.LoomEnv} {
		if *p != nil {
			s := **p
			*p = &s
		}
	}
	return &Handler{o: o, repo: channelsrepo.NewIntegrationsRepo(o.Store), grants: access.NewGrantsRepo(o.Store), requestLifetime: newRequestLifetime(o.Lifecycle)}, nil
}
func (h *Handler) UsesStore(s *state.Store) bool { return h.o.Store == s }

type route struct{ pattern, allow, kind, ws, channel, pathError string }

func resolveRoute(r *http.Request) route {
	parts := strings.Split(r.URL.EscapedPath(), "/")
	if len(parts) < 6 || parts[1] != "api" || parts[2] != "v1" || parts[3] != "workspaces" || parts[4] == "" || parts[5] != "integrations" {
		return route{}
	}
	rt := route{pattern: "/api/v1/workspaces/{id}/integrations"}
	rt.ws, _ = url.PathUnescape(parts[4])
	if !utf8.ValidString(rt.ws) {
		rt.pathError = "Invalid URL: Invalid UTF-8 in `id`"
	}
	switch {
	case len(parts) == 6:
		rt.allow = "GET,HEAD"
		rt.kind = "list"
	case len(parts) == 7 && parts[6] == "status":
		rt.pattern += "/status"
		rt.allow = "GET,HEAD"
		rt.kind = "status"
	case len(parts) == 7 && parts[6] == "seed-from-loom":
		rt.pattern += "/seed-from-loom"
		rt.allow = "POST"
		rt.kind = "seed"
	case len(parts) == 8 && parts[6] == "slack" && parts[7] == "directory":
		rt.pattern += "/slack/directory"
		rt.allow = "GET,HEAD"
		rt.kind = "directory"
	case len(parts) == 8 && parts[6] != "" && parts[7] == "test":
		rt.pattern += "/{channel}/test"
		rt.allow = "POST"
		rt.kind = "test"
		rt.channel, _ = url.PathUnescape(parts[6])
	case len(parts) == 7 && parts[6] != "":
		rt.pattern += "/{channel}"
		rt.allow = "PUT,DELETE"
		rt.kind = "integration"
		rt.channel, _ = url.PathUnescape(parts[6])
	default:
		return route{}
	}
	if !utf8.ValidString(rt.channel) {
		rt.pathError = "Invalid URL: Invalid UTF-8 in `channel`"
	}
	return rt
}
func (h *Handler) Handles(r *http.Request) bool { return resolveRoute(r).kind != "" }
func (h *Handler) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	if request.Method == http.MethodHead {
		w = headResponseWriter{w}
	}
	rt := resolveRoute(request)
	if rt.kind == "" {
		http.NotFound(w, request)
		return
	}
	telemetryrequest.SelectedRoute(request, rt.pattern)
	allowed := false
	for _, m := range strings.Split(rt.allow, ",") {
		if request.Method == m {
			allowed = true
		}
	}
	if !allowed {
		w.Header().Set("Allow", rt.allow)
		w.WriteHeader(405)
		return
	}
	r, done, ok := h.begin(w, request)
	if !ok {
		return
	}
	defer done()
	a, e := h.o.Resolve(r)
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
		detail := "share token is scoped to a single session"
		if a.Scope.OTPPending {
			detail = "share requires email-OTP verification"
		}
		problem(w, r, forbidden(detail))
		return
	}
	read := r.Method == "GET" || r.Method == "HEAD"
	human := a.ManagedSessionID == nil && a.MCPSessionID == nil
	r = r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !read}))
	if e = h.o.Guard(r, a, rt.pattern); e != nil {
		problem(w, r, e)
		return
	}
	cap := access.Edit
	if r.Method == http.MethodGet {
		cap = access.View
	}
	if e = h.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Channels, cap, "requires channels:"+cap.String()); e != nil {
		problem(w, r, e)
		return
	}
	if rt.pathError != "" {
		httpjson.Text(w, 400, rt.pathError)
		return
	}
	h.handle(w, r, a, rt)
}
func write(w http.ResponseWriter, r *http.Request, status int, value any) {
	var b bytes.Buffer
	encoder := json.NewEncoder(&b)
	encoder.SetEscapeHTML(false)
	if e := encoder.Encode(value); e != nil {
		http.Error(w, "internal: response serialization failed", 500)
		return
	}
	raw := bytes.TrimSuffix(b.Bytes(), []byte("\n"))
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(raw)
	}
}
func problem(w http.ResponseWriter, r *http.Request, e error) {
	status, p := core.AsProblem(e)
	write(w, r, status, p)
}
func forbidden(s string) error { return core.Error{Kind: core.Forbidden, Detail: s} }
func invalid(s string) error   { return core.Error{Kind: core.Invalid, Detail: s} }

// Axum's GET-derived HEAD strips every response body, including extractor
// rejections that bypass the ordinary JSON response helper.
type headResponseWriter struct{ http.ResponseWriter }

func (w headResponseWriter) Write(p []byte) (int, error) { return len(p), nil }
func (w headResponseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
