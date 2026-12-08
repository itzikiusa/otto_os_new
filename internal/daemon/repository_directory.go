package daemon

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/access"
	"otto/internal/agentpolicy"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/repodirectory"
	"otto/internal/sessionmanager"
	"otto/internal/sourceform"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	"strconv"
	"strings"
)

func repositoryDirectoryPattern(path string) string {
	switch path {
	case "/api/v1/git/repos/directory":
		return "/api/v1/git/repos/directory"
	case "/api/v1/git/repos/resolve":
		return "/api/v1/git/repos/resolve"
	}
	return ""
}
func repositoryDirectoryPath(path string) bool { return repositoryDirectoryPattern(path) != "" }

// The resolver uses the same concrete shared repositories as the governed MCP host.
// HTTP admission borrows its repositories and Manager; it starts no watcher or CLI.
func composeRepositoryDirectory(ctx context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, manager *sessionmanager.Manager, options BootOptions) (*borrowedHTTP, error) {
	if store == nil || tokens == nil || !tokens.UsesStore(store) || policy.store != store || policy.grants == nil || !policy.grants.UsesStore(store) || manager == nil {
		return nil, errors.New("repository directory requires actual shared state, token authority, grants, Manager and resolver")
	}
	lookup := options.ProviderHost.LookupEnv
	if lookup == nil {
		values := map[string]string{}
		for _, item := range options.Environment {
			if key, value, ok := strings.Cut(item, "="); ok {
				values[key] = value
			}
		}
		lookup = func(key string) (string, bool) { value, ok := values[key]; return value, ok }
	}
	resolver, e := repodirectory.New(repodirectory.Options{Store: store, Sessions: manager, Source: newDaemonRepoDirectorySource(ctx, store, options.Environment), LookupEnv: lookup})
	if e != nil {
		return nil, e
	}
	resolve := memoryHTTPResolve(tokens)
	caller := func(r *http.Request, a auth.Context) *string {
		sid := a.ManagedSessionID
		if sid == nil {
			sid = a.MCPSessionID
		}
		if sid == nil {
			return nil
		}
		s, e := manager.Get(r.Context(), *sid)
		if e != nil {
			return nil
		}
		return &s.WorkspaceID
	}
	leaf := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, e := resolve(r)
		if e != nil {
			repositoryDirectoryProblem(w, r, e)
			return
		}
		if a.MCPOnly {
			repositoryDirectoryProblem(w, r, forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"))
			return
		}
		if !agentpolicy.ReadOnlyRouteAllowed(r.Method, r.URL.EscapedPath()) {
			if e = policy.managedWrite(r, a); e != nil {
				repositoryDirectoryProblem(w, r, e)
				return
			}
		}
		if a.Scope != nil {
			detail := "share token is scoped to a single session"
			if a.Scope.OTPPending {
				detail = "share requires email-OTP verification"
			}
			repositoryDirectoryProblem(w, r, forbidden(detail))
			return
		}
		if e = policy.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Git, access.View, "requires git:view"); e != nil {
			repositoryDirectoryProblem(w, r, e)
			return
		}
		if r.Method != "GET" && r.Method != "HEAD" {
			w.Header().Set("Allow", "GET,HEAD")
			w.WriteHeader(405)
			return
		}
		names := []string{"workspace_id", "prefer_workspace_id"}
		if r.URL.EscapedPath() == "/api/v1/git/repos/resolve" {
			names = []string{"ref", "workspace_id"}
		}
		query := map[string]*string{}
		for _, p := range sourceform.Pairs(r.URL.RawQuery) {
			for _, name := range names {
				if p.Key == name {
					if _, ok := query[name]; ok {
						httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `"+name+"`")
						return
					}
					v := p.Value
					query[name] = &v
				}
			}
		}
		if r.URL.EscapedPath() == "/api/v1/git/repos/resolve" {
			current := caller(r, a)
			hit, e := resolver.Resolve(r.Context(), a, query["ref"], query["workspace_id"])
			if e != nil {
				repositoryDirectoryProblem(w, r, e)
				return
			}
			repositoryDirectoryJSON(w, r, map[string]any{"repo": repositoryDirectoryRow(hit.Entry, current), "matched_by": hit.MatchedBy.String()})
			return
		}
		// Source directory intentionally has no MCP pin: routed MCP credentials are
		// denied above; the governed tool's filler/pin policy is a separate boundary.
		entries, e := resolver.Visible(r.Context(), a.EffectiveUser, nil)
		if e != nil {
			repositoryDirectoryProblem(w, r, e)
			return
		}
		if q := query["workspace_id"]; q != nil && *q != "" {
			kept := entries[:0]
			for _, entry := range entries {
				if entry.Repo.WorkspaceID == *q {
					kept = append(kept, entry)
				}
			}
			entries = kept
		}
		current := query["prefer_workspace_id"]
		if current == nil || *current == "" {
			current = caller(r, a)
		}
		repodirectory.SortForListing(entries, current)
		rows := make([]map[string]any, 0, len(entries))
		workspaces := map[string]bool{}
		for _, entry := range entries {
			rows = append(rows, repositoryDirectoryRow(entry, current))
			workspaces[entry.Repo.WorkspaceID] = true
		}
		repositoryDirectoryJSON(w, r, map[string]any{"repos": rows, "current_workspace_id": current, "workspace_count": len(workspaces)})
	})
	return newBorrowedHTTP(ctx, leaf)
}
func repositoryDirectoryRow(e repodirectory.Entry, current *string) map[string]any {
	r := e.Row(current)
	return map[string]any{"id": r.ID, "name": r.Name, "path": r.Path, "remote_url": r.RemoteURL, "provider": r.Provider, "workspace_id": r.WorkspaceID, "workspace_name": r.WorkspaceName, "current": r.Current}
}
func repositoryDirectoryJSON(w http.ResponseWriter, r *http.Request, v any) {
	raw, e := orderedjson.Marshal(v)
	if e != nil {
		repositoryDirectoryProblem(w, r, e)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(200)
	if r.Method != "HEAD" {
		_, _ = w.Write(raw)
	}
}
func dispatchRepositoryDirectory(next http.Handler, owner *borrowedHTTP) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if pattern := repositoryDirectoryPattern(r.URL.EscapedPath()); owner != nil && pattern != "" {
			telemetryrequest.SelectedRoute(r, pattern)
			owner.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func repositoryDirectoryProblem(w http.ResponseWriter, r *http.Request, e error) {
	status, value := core.AsProblem(e)
	raw, _ := orderedjson.Marshal(value)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(raw)
	}
}
