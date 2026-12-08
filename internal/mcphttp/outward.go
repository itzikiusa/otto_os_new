package mcphttp

import (
	"encoding/json"
	"errors"
	"net/http"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/httpjson"
	"otto/internal/mcp"
	"otto/internal/mcp/agentrefs"
	"otto/internal/mcp/ottoserver"
	"otto/internal/mcprepo"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"otto/internal/state"
	"strings"
)

// OutwardOptions borrows the same application authorities used by native HTTP,
// the manager and UI sockets. It owns no token store, manager or client pool.
type OutwardOptions struct {
	Store               *state.Store
	Auth                *auth.Repo
	Grants              *access.GrantsRepo
	Runtime             *ottoserver.Runtime
	Service             *mcp.Service
	Sessions            agentrefs.SessionReader
	Events              *events.Bus
	Resolve             func(*http.Request) (auth.Context, error)
	Guard               RequestGuard
	Version             string
	DisableInstalledMCP bool
}
type OutwardHandler struct{ *Handler }

func NewOutward(options OutwardOptions) (*OutwardHandler, error) {
	if options.Store == nil || options.Auth == nil || options.Grants == nil || options.Runtime == nil || options.Service == nil || options.Sessions == nil || options.Events == nil || options.Resolve == nil || options.Guard == nil || options.Version == "" {
		return nil, errors.New("outward HTTP requires actual state, shared auth/grants, runtime, service, sessions, events, resolver, route-aware guard and version")
	}
	options.DisableInstalledMCP = options.DisableInstalledMCP || !mcp.ProviderTransportCompiled
	h := &Handler{options: Options{Store: options.Store, Service: options.Service, Resolve: options.Resolve, Guard: options.Guard, DisableInstalledMCP: options.DisableInstalledMCP}, grants: options.Grants, roles: access.NewRoleChecker(options.Store), outward: &options}
	h.registry = mcprepo.NewRegistry(options.Store)
	h.tools = mcprepo.NewTools(options.Store)
	h.resources = access.NewResourceAccessRepo(options.Store)
	h.authorizer = mcp.NewResourceAuthorizer(options.Store, h.tools)
	h.add("GET", "/mcp/gateway/tools", h.gatewayTools)
	h.add("POST", "/mcp/gateway/invoke", h.gatewayInvoke)
	h.add("POST", "/mcp/otto-tools/invoke", h.outwardInvoke)
	h.add("GET", "/mcp/otto-server", h.outwardStatus)
	h.add("PATCH", "/mcp/otto-server", h.outwardConfig)
	h.add("GET", "/mcp/otto-server/enabled", h.outwardEnabled)
	h.add("POST", "/mcp/tool-calls", h.recordToolCall)
	h.add("GET", "/mcp/auto-approve", h.listAutoRules)
	h.add("POST", "/mcp/auto-approve", h.createAutoRule)
	h.add("PATCH", "/mcp/auto-approve/{id}", h.updateAutoRule)
	h.add("DELETE", "/mcp/auto-approve/{id}", h.deleteAutoRule)
	h.add("GET", "/mcp/tokens", h.listOutwardTokens)
	h.add("POST", "/mcp/tokens", h.createOutwardToken)
	h.add("DELETE", "/mcp/tokens/{id}", h.revokeOutwardToken)
	h.add("POST", "/mcp/tokens/{id}/rotate", h.rotateOutwardToken)
	h.add("GET", "/workspaces/{wid}/mcp/session-attach", h.getSessionAttach)
	h.add("PATCH", "/workspaces/{wid}/mcp/session-attach", h.setSessionAttach)
	h.add("GET", "/mcp/http", h.rpcGet)
	h.add("POST", "/mcp/http", h.rpcPost)
	return &OutwardHandler{h}, nil
}

// MCPRestrictedRouteAllowed is the exact source feature_guard pattern list.
// The host still supplies its independently source-aware Guard; this helper is
// not permission for any native target, configuration or gateway operation.
func MCPRestrictedRouteAllowed(method, pattern string) bool {
	switch pattern {
	case "/api/v1/mcp/otto-tools/invoke", "/api/v1/mcp/tool-calls":
		return method == "POST"
	case "/api/v1/mcp/otto-server", "/api/v1/mcp/otto-server/enabled":
		return method == "GET"
	case "/api/v1/mcp/http":
		return method == "GET" || method == "POST"
	}
	return false
}
func (h *Handler) authorizeOutward(r *http.Request, a auth.Context, pattern string) error {
	read := r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS"
	*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human(a), RootWithheld: !human(a) && !read}))
	if a.MCPOnly && !MCPRestrictedRouteAllowed(r.Method, pattern) {
		return forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
	}
	if a.Scope != nil {
		if a.Scope.OTPPending {
			return forbidden("share requires email-OTP verification")
		}
		return forbidden("share token is scoped to a single session")
	}
	if err := h.options.Guard(r, a, pattern); err != nil {
		return err
	}
	if a.MCPOnly {
		return nil
	}
	// A managed session uses enabled native capabilities as its owner. Entering
	// their governed dispatcher is not MCP administration: the Runtime applies
	// enable/source/rules/approval and the actual target applies feature + RBAC.
	// Keep this after authentication, share rejection and the host source guard.
	if a.ManagedSessionID != nil {
		switch {
		case r.Method == http.MethodPost && (pattern == "/api/v1/mcp/otto-tools/invoke" || pattern == "/api/v1/mcp/tool-calls"):
			return nil
		case r.Method == http.MethodGet && pattern == "/api/v1/mcp/otto-server/enabled":
			return nil
		}
	}
	need := access.Edit
	if read {
		need = access.View
	}
	path := strings.TrimPrefix(pattern, "/api/v1")
	if path == "/mcp/gateway/tools" || path == "/mcp/gateway/invoke" {
		need = access.View
	}
	tokenRoute := path == "/mcp/tokens" || path == "/mcp/tokens/{id}" || path == "/mcp/tokens/{id}/rotate"
	serverSetting := path == "/mcp/otto-server" && !read
	if tokenRoute || serverSetting || (strings.HasPrefix(path, "/mcp/auto-approve") && !read) {
		need = access.Admin
	}
	if !read && !human(a) && (tokenRoute || serverSetting) {
		return forbidden("an agent session's or MCP credential cannot administer MCP tokens or server settings")
	}
	return h.requireMCPFeature(r.Context(), a, need, "requires mcp:"+need.String())
}

var outwardInvokeSchema = httpjson.Schema{Name: "OttoInvokeReq", Fields: []httpjson.Field{
	{Name: "tool", Kind: httpjson.String, Required: true},
	{Name: "arguments", Kind: httpjson.Value, Default: true},
	{Name: "dry_run", Kind: httpjson.Bool, Default: true},
	{Name: "wait_seconds", Kind: serdejson.Uint64, Nullable: true, Default: true},
	{Name: "profile", Kind: httpjson.String, Nullable: true, Default: true},
}}

func (h *Handler) outwardInvoke(c *call) (any, error) {
	var req struct {
		Tool        string          `json:"tool"`
		Arguments   json.RawMessage `json:"arguments"`
		DryRun      bool            `json:"dry_run"`
		WaitSeconds *uint64         `json:"wait_seconds"`
		Profile     *string         `json:"profile"`
	}
	if err := decode(c, outwardInvokeSchema, &req); err != nil {
		return nil, err
	}
	if err := h.enforceInvokeProfile(c.r.Context(), sourceMapQuery(c.r.URL.RawQuery), req.Profile, req.Tool); err != nil {
		return nil, err
	}
	var args any
	if len(req.Arguments) > 0 {
		var err error
		args, err = orderedjson.Decode(req.Arguments)
		if err != nil {
			return nil, err
		}
	}
	return h.outward.Runtime.InvokeLegacy(c.r.Context(), c.a, req.Tool, args, req.DryRun, req.WaitSeconds)
}
