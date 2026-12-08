// Package mcphttp implements the source control-plane HTTP boundary. It borrows
// concrete repositories/service and the daemon's independent request guard.
package mcphttp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/mcp"
	"otto/internal/mcp/caller"
	"otto/internal/mcp/valuejson"
	"otto/internal/mcprepo"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	"sort"
	"strconv"
	"strings"
)

type RequestGuard func(*http.Request, auth.Context, string) error
type Options struct {
	PrepareProviderCatalog func()
	DisableInstalledMCP    bool
	CapabilityGit          CapabilityGitHost
	Store                  *state.Store
	Service                *mcp.Service
	Secrets                secrets.SecretStore
	Resolve                func(*http.Request) (auth.Context, error)
	Guard                  RequestGuard

	// OnWorkspaceScopeChanged runs after a saved server scope change commits.
	OnWorkspaceScopeChanged func()
}
type route struct {
	method, pattern string
	run             func(*call) (any, error)
}
type Handler struct {
	capabilityGit func(context.Context, string, []string) (string, error)
	legacy        *legacyState
	outward       *OutwardOptions
	options       Options
	routes        []route
	registry      *mcprepo.Registry
	tools         *mcprepo.Tools
	resources     *access.ResourceAccessRepo
	authorizer    *mcp.ResourceAuthorizer
	roles         *access.RoleChecker
	grants        *access.GrantsRepo
}
type call struct {
	h      *Handler
	w      http.ResponseWriter
	r      *http.Request
	a      auth.Context
	params map[string]string
}
type emptyStatus int
type statusBody struct {
	status int
	body   any
}

var alreadyWritten = errors.New("source extraction rejection already written")

func New(options Options) (*Handler, error) {
	if options.Store == nil || options.Service == nil || options.Secrets == nil || options.Resolve == nil || options.Guard == nil {
		return nil, errors.New("mcphttp requires actual state, service, secret store, authentication resolver and independent request guard")
	}
	if options.CapabilityGit == nil {
		options.CapabilityGit = NewNeutralCapabilityGitHost()
	}
	options.DisableInstalledMCP = options.DisableInstalledMCP || !mcp.ProviderTransportCompiled
	h := &Handler{options: options, registry: mcprepo.NewRegistry(options.Store), tools: mcprepo.NewTools(options.Store), resources: access.NewResourceAccessRepo(options.Store), roles: access.NewRoleChecker(options.Store), grants: access.NewGrantsRepo(options.Store)}
	h.authorizer = mcp.NewResourceAuthorizer(options.Store, h.tools)
	h.add("GET", "/workspaces/{wid}/mcp/code-search", h.codeSearch)
	h.add("POST", "/workspaces/{wid}/mcp/context-packet", h.contextPacket)
	h.add("GET", "/workspaces/{wid}/mcp/proof-pack", h.proofPack)
	h.add("GET", "/workspaces/{wid}/mcp/servers", h.listServers)
	h.add("POST", "/workspaces/{wid}/mcp/servers", h.createServer)
	h.add("GET", "/mcp/servers/{id}", h.getServer)
	h.add("PATCH", "/mcp/servers/{id}", h.updateServer)
	h.add("DELETE", "/mcp/servers/{id}", h.deleteServer)
	h.add("POST", "/mcp/servers/{id}/health", h.healthServer)
	h.add("POST", "/mcp/servers/{id}/discover", h.discoverServer)
	h.add("GET", "/mcp/servers/{id}/tools", h.listTools)
	h.add("POST", "/mcp/servers/{id}/tools/{name}/invoke", h.invokeTool)
	h.add("PATCH", "/mcp/tools/{tool_id}", h.patchTool)
	h.add("GET", "/workspaces/{wid}/mcp/allowlist", h.getAllowlist)
	h.add("PUT", "/workspaces/{wid}/mcp/allowlist", h.setAllowlist)
	h.add("GET", "/mcp/approvals", h.listApprovals)
	h.add("GET", "/mcp/approvals/count", h.countApprovals)
	h.add("POST", "/mcp/approvals/{id}/decide", h.decideApproval)
	h.add("GET", "/mcp/audit", h.listAudit)
	h.add("GET", "/mcp/stats", h.stats)
	h.add("GET", "/mcp/policies", func(c *call) (any, error) {
		q, err := query(c, "workspace_id")
		if err != nil {
			return nil, err
		}
		return mcprepo.NewPolicies(options.Store).List(c.r.Context(), q.optional("workspace_id"))
	})
	h.add("POST", "/mcp/policies", h.createPolicy)
	h.add("PATCH", "/mcp/policies/{id}", h.updatePolicy)
	h.add("DELETE", "/mcp/policies/{id}", h.deletePolicy)
	h.add("GET", "/mcp/policies/export", h.exportPolicies)
	h.add("POST", "/mcp/policies/import", h.importPolicies)
	h.add("POST", "/mcp/policies/evaluate", h.evaluatePolicy)
	h.add("GET", "/mcp/profiles", h.listProfiles)
	h.add("POST", "/mcp/profiles", h.createProfile)
	h.add("PATCH", "/mcp/profiles/{id}", h.updateProfile)
	h.add("DELETE", "/mcp/profiles/{id}", h.deleteProfile)
	h.add("POST", "/mcp/profiles/{id}/default", h.defaultProfile)
	return h, nil
}
func (h *Handler) add(method, path string, run func(*call) (any, error)) {
	h.routes = append(h.routes, route{method, "/api/v1" + path, run})
}
func match(pattern, path string) (map[string]string, bool) {
	want, actual := strings.Split(pattern, "/"), strings.Split(path, "/")
	if len(want) != len(actual) {
		return nil, false
	}
	out := map[string]string{}
	for i, segment := range want {
		if strings.HasPrefix(segment, "{") && strings.HasSuffix(segment, "}") {
			if actual[i] == "" {
				return nil, false
			}
			value, err := url.PathUnescape(actual[i])
			if err != nil {
				return nil, false
			}
			out[segment[1:len(segment)-1]] = value
		} else if segment != actual[i] {
			return nil, false
		}
	}
	return out, true
}
func (h *Handler) Handles(r *http.Request) bool {
	for _, route := range h.routes {
		if _, ok := match(route.pattern, r.URL.EscapedPath()); ok {
			return true
		}
	}
	return false
}
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	allow := []string{}
	// Axum gives static routes precedence over capture routes even when the
	// requested method is absent from that static route. Do not let DELETE
	// /policies/export become a deletion of the id "export".
	selected := ""
	best := -1
	for _, route := range h.routes {
		if _, ok := match(route.pattern, r.URL.EscapedPath()); !ok {
			continue
		}
		score := 0
		for _, segment := range strings.Split(route.pattern, "/") {
			if !strings.HasPrefix(segment, "{") {
				score++
			}
		}
		if score > best {
			best = score
			selected = route.pattern
		}
	}
	telemetryrequest.SelectedRoute(r, selected)
	for _, route := range h.routes {
		if route.pattern != selected {
			continue
		}
		params, ok := match(route.pattern, r.URL.EscapedPath())
		if !ok {
			continue
		}
		allow = append(allow, route.method)
		if r.Method != route.method && !(r.Method == "HEAD" && route.method == "GET") {
			continue
		}
		a, ok := h.authorizeCall(w, r, route.pattern)
		if !ok {
			return
		}
		if h.options.DisableInstalledMCP && installedMCPRoute(route.pattern) {
			writeJSON(w, r, http.StatusServiceUnavailable, core.Problem{Code: "feature_disabled", Message: "installed MCP runtime is disabled in this edition"})
			return
		}
		body, err := route.run(&call{h: h, w: w, r: r, a: a, params: params})
		if errors.Is(err, alreadyWritten) {
			return
		}
		if err != nil {
			problem(w, r, err)
			return
		}
		if status, ok := body.(emptyStatus); ok {
			w.WriteHeader(int(status))
			return
		}
		if result, ok := body.(statusBody); ok {
			writeJSON(w, r, result.status, result.body)
			return
		}
		writeJSON(w, r, 200, body)
		return
	}
	if len(allow) > 0 {
		// Protected source Router::route_layer also wraps method fallback.
		// Keep this addition scoped to the three workspace capability routes.
		if workspaceCapabilityRoute(selected) {
			if _, ok := h.authorizeCall(w, r, selected); !ok {
				return
			}
		}
		sort.Strings(allow)
		if contains(allow, "GET") {
			allow = append(allow, "HEAD")
		}
		w.Header().Set("Allow", strings.Join(allow, ","))
		w.WriteHeader(405)
		return
	}
	problem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
}

// The matched router templates separate saved-provider routes from the
// generic Otto tool surface, which also lives under /mcp.
func installedMCPRoute(pattern string) bool {
	switch pattern {
	case "/api/v1/workspaces/{wid}/mcp/servers", "/api/v1/workspaces/{wid}/mcp/allowlist",
		"/api/v1/workspaces/{id}/mcp-servers", "/api/v1/mcp-servers/{id}",
		"/api/v1/mcp/gateway/invoke", "/api/v1/mcp/policies":
		return true
	}
	return strings.HasPrefix(pattern, "/api/v1/mcp/servers/") ||
		strings.HasPrefix(pattern, "/api/v1/mcp/tools/") ||
		strings.HasPrefix(pattern, "/api/v1/mcp/policies/")
}

// The source protected router authenticates first, then hides scratch families,
// then evaluates the feature guard, including its matched-method fallback.
func (h *Handler) authorizeCall(w http.ResponseWriter, r *http.Request, pattern string) (auth.Context, bool) {
	a, err := h.options.Resolve(r)
	if err == nil && a.EffectiveUser.ID == "" {
		err = core.Error{Kind: core.Unauthorized}
	}
	if err != nil {
		problem(w, r, err)
		return auth.Context{}, false
	}
	if workspaceCapabilityRoute(pattern) {
		params, matched := match(pattern, r.URL.EscapedPath())
		if matched && params["wid"] == "scratch" {
			w.WriteHeader(http.StatusNotFound)
			return auth.Context{}, false
		}
	}
	if err = h.authorize(r, a, pattern); err != nil {
		problem(w, r, err)
		return auth.Context{}, false
	}
	return a, true
}
func workspaceCapabilityRoute(pattern string) bool {
	switch pattern {
	case "/api/v1/workspaces/{wid}/mcp/code-search", "/api/v1/workspaces/{wid}/mcp/context-packet", "/api/v1/workspaces/{wid}/mcp/proof-pack":
		return true
	}
	return false
}
func contains(items []string, value string) bool {
	for _, item := range items {
		if item == value {
			return true
		}
	}
	return false
}
func human(a auth.Context) bool {
	return caller.IsHuman(a)
}

// MCP administration honors the request's root ceiling. Ordinary feature
// access follows the effective identity and its existing grants.
func (h *Handler) requireMCPFeature(ctx context.Context, a auth.Context, need access.Capability, denied string) error {
	user := a.EffectiveUser
	if need == access.Admin {
		user.IsRoot = auth.RootAuthority(ctx, user)
	}
	return h.grants.CheckGlobal(ctx, user, access.Mcp, need, denied)
}

func (h *Handler) authorize(r *http.Request, a auth.Context, pattern string) error {
	if h.outward != nil {
		return h.authorizeOutward(r, a, pattern)
	}
	read := r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS"
	*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human(a), RootWithheld: !human(a) && !read}))
	if a.MCPOnly {
		return forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
	}
	if a.Scope != nil {
		detail := "share token is scoped to a single session"
		if a.Scope.OTPPending {
			detail = "share requires email-OTP verification"
		}
		return forbidden(detail)
	}
	if err := h.options.Guard(r, a, pattern); err != nil {
		return err
	}
	path := strings.TrimPrefix(pattern, "/api/v1")
	if r.Method == "HEAD" && (strings.HasSuffix(path, "/mcp/code-search") || strings.HasSuffix(path, "/mcp/proof-pack")) {
		read = false
	}
	need := access.Edit
	if h.legacy != nil {
		need = access.Admin
	}
	if read {
		need = access.View
	}
	policyRoute := path == "/mcp/policies" || strings.HasPrefix(path, "/mcp/policies/")
	if policyRoute || strings.HasSuffix(path, "/approvals/{id}/decide") {
		need = access.Admin
	}
	if !read && !human(a) {
		switch {
		case policyRoute && path != "/mcp/policies/evaluate":
			return forbidden("an agent session's or MCP credential cannot administer MCP policies")
		case path == "/mcp/tools/{tool_id}" || path == "/workspaces/{wid}/mcp/allowlist":
			return forbidden("an agent session's or MCP credential cannot modify MCP tool permissions or allowlists")
		}
	}
	if (path == "/mcp/profiles" || strings.HasPrefix(path, "/mcp/profiles/")) && !read {
		need = access.Admin
	}
	denied := "requires mcp:" + need.String()
	// These handlers require a person before changing state. Keep their
	// ordinary feature admission so decoding and the person check own the reply.
	switch {
	case r.Method == http.MethodPost && (path == "/mcp/approvals/{id}/decide" ||
		path == "/mcp/profiles" || path == "/mcp/profiles/{id}/default"),
		(r.Method == http.MethodPatch || r.Method == http.MethodDelete) && path == "/mcp/profiles/{id}":
		return h.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Mcp, need, denied)
	}
	return h.requireMCPFeature(r.Context(), a, need, denied)
}
func forbidden(detail string) error { return core.Error{Kind: core.Forbidden, Detail: detail} }
func invalid(detail string) error   { return core.Error{Kind: core.Invalid, Detail: detail} }
func problem(w http.ResponseWriter, r *http.Request, err error) {
	status, value := core.AsProblem(err)
	writeJSON(w, r, status, value)
}
func writeJSON(w http.ResponseWriter, r *http.Request, status int, value any) {
	raw, err := valuejson.Marshal(value)
	if err != nil {
		status = 500
		raw = []byte(`{"code":"internal","message":"internal: JSON encoding failed"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(raw)
	}
}
func decode(c *call, schema httpjson.Schema, target any) error {
	fields, ok := httpjson.Decode(c.w, c.r, schema)
	if !ok {
		return alreadyWritten
	}
	raw, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, target)
}
func (c *call) requireWS(ws string, min auth.Role) error {
	return c.h.roles.Check(c.r.Context(), c.a.EffectiveUser, ws, min)
}
func (c *call) requireSharedResource(server mcp.ServerDetail, workspace, operation string, child *string, legacy auth.Role) (access.AccessPolicy, error) {
	ctx := c.r.Context()
	available, err := c.h.registry.IsAvailable(ctx, server.ID, workspace)
	if err != nil {
		return access.AccessPolicy{}, err
	}
	if !available {
		return access.AccessPolicy{}, forbidden("this MCP server is not available in that workspace")
	}
	policy, err := c.h.resources.GetLivePolicy(ctx, access.MCPServer, server.ID)
	if err != nil {
		return policy, err
	}
	role := auth.Viewer
	if policy.Mode == access.Legacy {
		role = legacy
	}
	if err = c.requireWS(workspace, role); err != nil {
		return policy, err
	}
	checks := []mcp.ResourceCheck{{Operation: "discover", Child: child}}
	if operation != "discover" {
		checks = append(checks, mcp.ResourceCheck{Operation: operation, Child: child})
	}
	allowed, err := c.h.authorizer.AllowedInWorkspace(ctx, &mcp.CallerAccess{}, policy, server, c.a.EffectiveUser, workspace, checks)
	if err != nil {
		return policy, err
	}
	if !allowed[0] {
		return policy, core.Error{Kind: core.NotFound, Detail: "MCP server"}
	}
	if len(allowed) > 1 && !allowed[1] {
		return policy, forbidden("MCP resource operation denied")
	}
	return policy, nil
}

func (c *call) requireResource(server mcp.ServerDetail, op string, child *string, legacy auth.Role) error {
	policy, err := c.h.resources.GetPolicy(c.r.Context(), access.MCPServer, server.ID)
	if err != nil {
		return err
	}
	min := auth.Viewer
	if policy.Mode == access.Legacy {
		min = legacy
	}
	if err = c.requireWS(server.WorkspaceID, min); err != nil {
		return err
	}
	allowed, err := c.h.authorizer.ResourceAllowed(c.r.Context(), server, c.a.EffectiveUser, "discover", child)
	if err != nil {
		return err
	}
	if !allowed {
		return core.Error{Kind: core.NotFound, Detail: "MCP server"}
	}
	allowed, err = c.h.authorizer.ResourceAllowed(c.r.Context(), server, c.a.EffectiveUser, op, child)
	if err != nil {
		return err
	}
	if !allowed {
		return forbidden("MCP resource operation denied")
	}
	return nil
}
