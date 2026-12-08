// Package httpapi implements the existing runtime-plugin HTTP surface. It owns
// authorization at this boundary and never delegates it to an allow-all hook.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"otto/internal/telemetryrequest"
	"strconv"
	"strings"
	"unicode/utf8"

	"otto/internal/access"
	"otto/internal/audit"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/identity"
	"otto/internal/plugins/protocol"
	"otto/internal/plugins/supervisor"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
)

type Host interface {
	Repos(context.Context) ([]protocol.HostRepo, error)
	JiraAccounts(context.Context) ([]protocol.HostJiraAccount, error)
	JiraCredentials(context.Context, string) (protocol.HostJiraCredentials, error)
	RunAgent(context.Context, protocol.AgentRunRequest) (string, error)
}

// AuditEntry is the optional observer payload; durable audit is always written
// through Store, independently of this best-effort observer.
type AuditEntry struct {
	UserID, Action, Target string
	Detail                 any
}
type Options struct {
	// Context optionally captures a host lifetime; supervisor shutdown always applies.
	Context context.Context
	Manager *supervisor.Manager
	Tokens  *auth.Repo
	Grants  *access.GrantsRepo
	Store   *state.Store
	Host    Host
	Audit   func(context.Context, AuditEntry)
	// Client may shorten deadlines in isolated tests. Nil uses protocol bounds.
	Client *http.Client
}
type Handler struct {
	lifetime    *handlerLifetime
	o           Options
	client      *http.Client
	audit       *audit.AuditRepo
	ownedClient *http.Client
}

func New(o Options) (http.Handler, error) {
	if o.Manager == nil || o.Tokens == nil || o.Grants == nil || o.Store == nil || o.Host == nil {
		return nil, errors.New("plugin HTTP requires supervisor, auth/grant/state repositories and real host services")
	}
	client := o.Client
	if client == nil {
		client = proxyClient()
	}
	life, err := newHandlerLifetime(o.Context, o.Manager.Context())
	if err != nil {
		return nil, err
	}
	h := &Handler{o: o, client: client, audit: audit.New(o.Store), lifetime: life}
	if o.Client == nil {
		h.ownedClient = client
	}
	return h, nil
}
func Handles(path string) bool {
	if kind, _, _, _ := route(path); kind != "" {
		return true
	}
	switch path {
	case "/api/v1/plugin-host/repos", "/api/v1/plugin-host/jira/accounts", "/api/v1/plugin-host/jira/credentials", "/api/v1/plugin-host/agents/run":
		return true
	}
	if raw, ok := strings.CutPrefix(path, "/plugins/"); ok {
		slug, tail, found := strings.Cut(raw, "/")
		return found && slug != "" && (tail == "ui" || strings.HasPrefix(tail, "ui/"))
	}
	return false
}

func (h *Handler) serveHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.EscapedPath()
	if strings.HasPrefix(path, "/plugins/") {
		h.asset(w, r, path)
		return
	}
	if strings.HasPrefix(path, "/api/v1/plugin-host/") {
		h.host(w, r, strings.TrimPrefix(path, "/api/v1/plugin-host"))
		return
	}
	kind, slug, rest, allowed, pattern := routeBinding(path)
	if kind == "" {
		http.NotFound(w, r)
		return
	}
	telemetryrequest.SelectedRoute(r, pattern)
	credential, err := h.authenticate(r)
	if err != nil {
		problem(w, r, err)
		return
	}
	isHuman := human(credential)
	if credential.MCPOnly {
		fail(w, r, core.Forbidden, "mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
		return
	}
	read := r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS"
	if (kind == "admin" || kind == "grants") && !read && !isHuman {
		fail(w, r, core.Forbidden, "an agent session's credential cannot administer Otto or decide a human approval — a person signed in to Otto must do this")
		return
	}
	r = r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !isHuman, RootWithheld: !isHuman && !read && (kind == "admin" || kind == "grants")}))
	if r.Method != "GET" && r.Method != "HEAD" && r.Method != "OPTIONS" {
		session := credential.ManagedSessionID
		if session == nil {
			session = credential.MCPSessionID
		}
		if session != nil && h.readOnly(r.Context(), *session) {
			fail(w, r, core.Forbidden, "this agent session is read-only: it may read but not change anything")
			return
		}
	}
	if credential.Scope != nil {
		message := "share token is scoped to a single session"
		if credential.Scope.OTPPending {
			message = "share requires email-OTP verification"
		}
		fail(w, r, core.Forbidden, message)
		return
	}
	// Source protected Router layers also guard MethodRouter fallback. The
	// handler-only require_root predicate runs only for supported methods.
	if kind == "admin" || kind == "grants" {
		feature := access.Settings
		if kind == "grants" {
			feature = access.Users
		}
		if err := h.o.Grants.CheckGlobal(r.Context(), credential.EffectiveUser, feature, access.Admin, "requires "+feature.String()+":admin"); err != nil {
			problem(w, r, err)
			return
		}
	}
	if allowed != "" && !methodAllowed(r.Method, allowed) {
		methodNotAllowed(w, allowed)
		return
	}
	// Supported source handlers extract Path before their handler root gate.
	// Decode once here, after the outer auth/feature/method checks; concrete
	// handlers below consume the decoded value without unescaping it again.
	if kind == "grants" || kind == "admin" && slug != "" {
		name := "slug"
		if kind == "grants" {
			name = "id"
		}
		var ok bool
		slug, ok = pathValue(w, r, slug, name)
		if !ok {
			return
		}
	}
	// These two source handlers extract Json after the outer policy/method
	// gates but before their handler-level root check. Their concrete handlers
	// enforce root immediately after extraction, before any state access/effect.
	extractsJSON := kind == "admin" && rest == "install" || kind == "grants" && r.Method == "PUT"
	if (kind == "admin" || kind == "grants") && !extractsJSON && !credential.EffectiveUser.IsRoot {
		fail(w, r, core.Forbidden, "requires root")
		return
	}
	switch kind {
	case "capabilities":
		h.capabilities(w, r, credential.EffectiveUser)
	case "list":
		h.list(w, r)
	case "proxy":
		if !credential.EffectiveUser.IsRoot {
			cap, err := h.o.Grants.CapabilityOfPlugin(r.Context(), credential.EffectiveUser, slug)
			if err != nil {
				problem(w, r, err)
				return
			}
			need := access.Edit
			if r.Method == "GET" {
				need = access.View
			}
			if cap < need {
				fail(w, r, core.Forbidden, "requires plugin "+slug+":"+need.String())
				return
			}
		}
		h.proxy(w, r, slug, rest, credential.EffectiveUser)
	case "admin":
		h.admin(w, r, slug, rest, credential.EffectiveUser)
	case "grants":
		h.pluginGrants(w, r, slug, credential.EffectiveUser)
	}
}
func route(path string) (kind, slug, rest, allowed string) {
	kind, slug, rest, allowed, _ = routeBinding(path)
	return
}
func routeBinding(path string) (kind, slug, rest, allowed, pattern string) {
	if path == "/api/v1/auth/capabilities" {
		return "capabilities", "", "", "GET,HEAD", "/api/v1/auth/capabilities"
	}
	if path == "/api/v1/plugins" {
		return "list", "", "", "GET,HEAD", "/api/v1/plugins"
	}
	if raw, ok := strings.CutPrefix(path, "/api/v1/plugins/"); ok {
		var separated bool
		slug, rest, separated = strings.Cut(raw, "/")
		if separated && rest == "" {
			return "", "", "", "", ""
		}
		if slug != "" {
			pattern = "/api/v1/plugins/{slug}"
			if separated {
				pattern += "/{*rest}"
			}
			return "proxy", slug, rest, "", pattern
		}
		return
	}
	if path == "/api/v1/plugin-admin" {
		return "admin", "", "list", "GET,HEAD", "/api/v1/plugin-admin"
	}
	if path == "/api/v1/plugin-admin/install" {
		return "admin", "", "install", "POST", "/api/v1/plugin-admin/install"
	}
	if raw, ok := strings.CutPrefix(path, "/api/v1/plugin-admin/"); ok {
		var separated bool
		slug, rest, separated = strings.Cut(raw, "/")
		if separated && rest == "" {
			return "", "", "", "", ""
		}
		if slug == "" {
			return "", "", "", "", ""
		}
		if rest == "" {
			return "admin", slug, "remove", "DELETE", "/api/v1/plugin-admin/{slug}"
		}
		if rest == "enable" || rest == "disable" {
			return "admin", slug, rest, "POST", "/api/v1/plugin-admin/{slug}/" + rest
		}
	}
	if raw, ok := strings.CutPrefix(path, "/api/v1/users/"); ok {
		slug, rest, _ = strings.Cut(raw, "/")
		if slug != "" && rest == "plugin-grants" {
			return "grants", slug, "", "GET,HEAD,PUT", "/api/v1/users/{id}/plugin-grants"
		}
	}
	return "", "", "", "", ""
}
func (h *Handler) authenticate(r *http.Request) (auth.Context, error) {
	header := r.Header.Get("Authorization")
	if !strings.HasPrefix(header, "Bearer ") && !strings.HasPrefix(header, "bearer ") {
		return auth.Context{}, core.Error{Kind: core.Unauthorized}
	}
	return h.o.Tokens.Authenticate(r.Context(), header[7:])
}
func human(a auth.Context) bool {
	return a.ManagedSessionID == nil && a.MCPSessionID == nil && !a.MCPOnly && a.Scope == nil
}
func (h *Handler) readOnly(ctx context.Context, id string) bool {
	s, err := sessionsrepo.New(h.o.Store).Get(ctx, id)
	if err != nil {
		return true
	}
	var metadata map[string]json.RawMessage
	if json.Unmarshal(s.Meta, &metadata) != nil {
		return false
	}
	var readOnly bool
	_ = json.Unmarshal(metadata["read_only"], &readOnly)
	return readOnly
}
func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	rows, err := h.o.Manager.Registry().List(r.Context())
	if err != nil {
		problem(w, r, err)
		return
	}
	out := []protocol.Nav{}
	for _, p := range rows {
		if p.Enabled {
			running, _ := h.o.Manager.Runtime(p.Slug)
			out = append(out, protocol.Nav{Slug: p.Slug, Name: p.Name, Icon: p.Icon, HasUI: p.UIDir != nil, Running: running})
		}
	}
	jsonResponse(w, r, 200, out)
}
func (h *Handler) admin(w http.ResponseWriter, r *http.Request, slug, action string, user identity.User) {
	switch action {
	case "list":
		rows, err := h.o.Manager.Registry().List(r.Context())
		if err != nil {
			problem(w, r, err)
			return
		}
		out := []protocol.AdminRecord{}
		for _, p := range rows {
			running, cause := h.o.Manager.Runtime(p.Slug)
			out = append(out, protocol.AdminRecord{Record: p, Running: running, LastError: cause})
		}
		jsonResponse(w, r, 200, out)
	case "install":
		fields, ok := httpjson.Decode(w, r, httpjson.Schema{Name: "InstallReq", Fields: []httpjson.Field{{Name: "source", Kind: httpjson.String, Required: true}}})
		if !ok {
			return
		}
		if !user.IsRoot {
			fail(w, r, core.Forbidden, "requires root")
			return
		}
		source := *httpjson.StringField(fields, "source")
		p, err := h.o.Manager.Install(r.Context(), source)
		if err != nil {
			problem(w, r, err)
			return
		}
		h.recordAudit(r.Context(), AuditEntry{user.ID, "plugin.installed", p.Slug, map[string]any{"source": strings.TrimSpace(source)}})
		jsonResponse(w, r, 200, p)
	case "enable":
		p, err := h.o.Manager.Enable(r.Context(), slug)
		if err != nil {
			problem(w, r, err)
			return
		}
		jsonResponse(w, r, 200, p)
	case "disable":
		if err := h.o.Manager.Disable(r.Context(), slug); err != nil {
			problem(w, r, err)
			return
		}
		w.WriteHeader(204)
	case "remove":
		if err := h.o.Manager.Remove(r.Context(), slug); err != nil {
			problem(w, r, err)
			return
		}
		h.recordAudit(r.Context(), AuditEntry{user.ID, "plugin.removed", slug, nil})
		w.WriteHeader(204)
	}
}
func (h *Handler) recordAudit(ctx context.Context, entry AuditEntry) {
	var detail *json.RawMessage
	if entry.Detail != nil {
		raw, err := json.Marshal(entry.Detail)
		if err == nil {
			value := json.RawMessage(raw)
			detail = &value
		}
	}
	_, _ = h.audit.Insert(ctx, audit.NewAuditEntry{UserID: &entry.UserID, Action: entry.Action, Target: &entry.Target, Detail: detail})
	if h.o.Audit != nil {
		h.o.Audit(ctx, entry)
	}
}
func methodAllowed(method, allowed string) bool {
	for _, candidate := range strings.Split(allowed, ",") {
		if candidate == method {
			return true
		}
	}
	return false
}
func methodNotAllowed(w http.ResponseWriter, allowed string) {
	w.Header().Set("Allow", allowed)
	w.WriteHeader(405)
}
func jsonResponse(w http.ResponseWriter, r *http.Request, status int, value any) {
	raw, err := json.Marshal(value)
	if err != nil {
		fail(w, r, core.Internal, "serialize plugin response")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(raw)
	}
}
func text(w http.ResponseWriter, r *http.Request, status int, value string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(value)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write([]byte(value))
	}
}
func problem(w http.ResponseWriter, r *http.Request, err error) {
	status, body := core.AsProblem(err)
	jsonResponse(w, r, status, body)
}
func fail(w http.ResponseWriter, r *http.Request, kind core.Kind, detail string) {
	problem(w, r, core.Error{Kind: kind, Detail: detail})
}
func pathValue(w http.ResponseWriter, r *http.Request, raw, name string) (string, bool) {
	decoded, err := url.PathUnescape(raw)
	if err != nil || !utf8.ValidString(decoded) {
		text(w, r, 400, "Invalid URL: Invalid UTF-8 in `"+name+"`")
		return "", false
	}
	return decoded, true
}
