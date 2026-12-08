package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/databasechangeshttp"
	"otto/internal/serdejson"
	"otto/internal/state"
)

// This is the policy.rs/feature_guard.rs matrix for the mounted auth slice,
// not a permissive fallback for future feature routes. Every other route denies.
type authRoutePolicy struct {
	store  *state.Store
	grants *access.GrantsRepo
}

func (p authRoutePolicy) Authorize(request *http.Request, credential auth.Context) error {
	path, method := request.URL.EscapedPath(), request.Method
	write := method != http.MethodGet && method != http.MethodHead && method != http.MethodOptions
	human := credential.ManagedSessionID == nil && credential.MCPSessionID == nil && !credential.MCPOnly && credential.Scope == nil
	users := path == "/api/v1/users" || singleChild(path, "/api/v1/users/")
	if !human && write {
		if path == "/api/v1/auth/tokens" {
			return forbidden("an agent session's credential cannot reveal or mint credentials — a person signed in to Otto must do this")
		}
		if users {
			return forbidden("an agent session's credential cannot administer Otto or decide a human approval — a person signed in to Otto must do this")
		}
	}
	if write {
		session := credential.ManagedSessionID
		if session == nil {
			session = credential.MCPSessionID
		}
		if session != nil && p.sessionReadOnly(request.Context(), *session) {
			return forbidden("this agent session is read-only: it may read but not change anything")
		}
	}
	if users {
		if p.grants == nil {
			return forbidden("requires users:admin")
		}
		return p.grants.CheckGlobal(request.Context(), credential.EffectiveUser, access.Users, access.Admin, "requires users:admin")
	}
	switch path {
	case "/api/v1/auth/me", "/api/v1/auth/logout", "/api/v1/auth/tokens", "/api/v1/share/whoami":
		return nil
	}
	if singleChild(path, "/api/v1/auth/tokens/") {
		return nil
	}
	return forbidden("route not permitted")
}

func forbidden(message string) error { return core.Error{Kind: core.Forbidden, Detail: message} }
func singleChild(path, prefix string) bool {
	tail, ok := strings.CutPrefix(path, prefix)
	return ok && tail != "" && !strings.Contains(tail, "/")
}

// Source SessionsRepo::get validates these fields before SessionBinding can
// answer read_only. Read all source row fields and fail closed on missing rows,
// corrupt enums/timestamps/JSON, scan errors or state failures. This helper
// exposes no session CRUD or runtime/session-manager parity claim.
func (p authRoutePolicy) sessionReadOnly(ctx context.Context, id string) bool {
	if p.store == nil {
		return true
	}
	var sid, workspace, kind, provider, title, status, cwd, creator, created, last, metadata string
	var providerID, connectionID sql.NullString
	var archived int64
	err := p.store.Reader.QueryRowContext(ctx, `SELECT id,workspace_id,kind,provider,title,status,cwd,
	 provider_session_id,connection_id,created_by,created_at,last_active_at,archived,meta_json
	 FROM sessions WHERE id=?`, id).Scan(&sid, &workspace, &kind, &provider, &title, &status, &cwd, &providerID, &connectionID, &creator, &created, &last, &archived, &metadata)
	if err != nil {
		return true
	}
	if kind != "agent" && kind != "connection" {
		return true
	}
	switch status {
	case "running", "working", "idle", "exited", "reconnectable":
	default:
		return true
	}
	if _, err := chronotime.ParseRFC3339(created); err != nil {
		return true
	}
	if _, err := chronotime.ParseRFC3339(last); err != nil {
		return true
	}
	var value any
	if _, err := serdejson.ParseValue([]byte(metadata)); err != nil {
		return true
	}
	if err := json.Unmarshal([]byte(metadata), &value); err != nil {
		return true
	}
	object, ok := value.(map[string]any)
	if !ok {
		return false
	}
	readOnly, _ := object["read_only"].(bool)
	return readOnly
}

func allowedMethods(path string) string {
	if matchedRoute(path, jenkinsConsoleLogRoute) || matchedRoute(path, jenkinsStageLogRoute) {
		return "GET,HEAD"
	}
	if route, ok := matchUserAdministration(path); ok {
		return route.allow
	}
	if route, _, ok := databasechangeshttp.Match(path); ok {
		return route.Methods
	}
	for _, routes := range [][]authRoute{handoverRoutes, sftpRoutes, workspaceRoutes, connectionRoutes, connectionImportRoutes, filesystemRoutes, contextRoutes, defaultSoulRoutes, libraryRoutes, sessionRoutes, adminSessionRoutes, nameThemeRoutes, repoRulesRoutes, findingManualRoutes, networkProfileRoutes, containerInventoryRoutes} {
		for _, route := range routes {
			if matchedRoute(path, route.path) {
				return strings.Join(route.methods, ",")
			}
		}
	}
	switch path {
	case "/api/v1/settings":
		return "GET,HEAD,PUT"
	case "/api/v1/health", "/api/v1/meta", "/api/v1/auth/me", "/api/v1/share/whoami":
		return "GET,HEAD"
	case "/api/v1/onboarding/root", "/api/v1/auth/login", "/api/v1/auth/logout", "/api/v1/share/verify", "/api/v1/share/extend":
		return "POST"
	case "/api/v1/auth/tokens", "/api/v1/users":
		return "GET,HEAD,POST"
	}
	if singleChild(path, "/api/v1/auth/tokens/") {
		return "DELETE"
	}
	if singleChild(path, "/api/v1/users/") {
		return "PATCH,DELETE"
	}
	return ""
}

func matchedRoute(path, pattern string) bool {
	a, b := strings.Split(path, "/"), strings.Split(pattern, "/")
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if strings.HasPrefix(b[i], ":") {
			if a[i] == "" {
				return false
			}
		} else if a[i] != b[i] {
			return false
		}
	}
	return true
}
