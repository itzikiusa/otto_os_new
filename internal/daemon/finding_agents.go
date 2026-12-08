package daemon

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/e2eprotocol"
	"otto/internal/events"
	"otto/internal/findingagents"
	"otto/internal/mcp/caller"
	"otto/internal/meta"
	"otto/internal/ownedcommand"
	"otto/internal/sessionmanager"
	"otto/internal/state"
	"path/filepath"
)

type findingAgentRuntime struct {
	service *findingagents.Service
	http    *borrowedHTTP
}

func composeFindingAgents(ctx context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, manager *sessionmanager.Manager, providers *meta.Registry, bus *events.Bus, gitOptions daemonGitOptions, neutralGit bool, options BootOptions, captureDir, worktreeTemp string) (*findingAgentRuntime, error) {
	if ctx == nil || store == nil || tokens == nil || !tokens.UsesStore(store) || policy.store != store || policy.grants == nil || !policy.grants.UsesStore(store) || manager == nil || !manager.UsesStore(store) || !manager.UsesProviders(providers) || bus == nil || !filepath.IsAbs(captureDir) {
		return nil, errors.New("finding agents require actual shared manager/providers/state/Git/events/authentication and lifetime")
	}
	host := options.findingAgentHost
	if host == nil {
		runner, e := ownedcommand.NewExecutor(ctx, ownedcommand.ExecutorOptions{Environment: append([]string{}, options.Environment...), TempDir: captureDir})
		if e != nil {
			return nil, e
		}
		if gitOptions.Environment == nil {
			gitOptions.Environment = append([]string{}, options.Environment...)
		}
		concrete, e := findingagents.NewNativeHost(newDaemonFindingNativeHostOptions(store, manager, runner, gitOptions, worktreeTemp))
		if e != nil {
			runner.Close(context.Background())
			return nil, e
		}
		host = concrete
	}
	flag, _ := orchestratorLookup(options)("OTTO_E2E")
	faOptions := findingagents.Options{Store: store, Events: bus, Host: host, Providers: providers, Environment: options.Environment, IsolatedE2E: e2eprotocol.Enabled(flag)}
	if neutralGit {
		faOptions.Repos = findingagents.NewNeutralRepoLookup()
	}
	service, e := findingagents.New(ctx, faOptions)
	if e != nil {
		if closer, ok := host.(interface{ Close(context.Context) error }); ok {
			closer.Close(context.Background())
		}
		return nil, e
	}
	guard := func(r *http.Request, a auth.Context, pattern string) error {
		if a.MCPOnly {
			return forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
		}
		read := r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions
		human := caller.IsHuman(a)
		*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !read}))
		if e := policy.managedWrite(r, a); e != nil {
			return e
		}
		if a.Scope != nil {
			detail := "share token is scoped to a single session"
			if a.Scope.OTPPending {
				detail = "share requires email-OTP verification"
			}
			return forbidden(detail)
		}
		need := access.Edit
		if r.Method == http.MethodGet {
			need = access.View
		}
		return policy.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Git, need, "requires git:"+need.String())
	}
	leaf, e := findingagents.NewHTTP(findingagents.HTTPOptions{Service: service, Resolve: memoryHTTPResolve(tokens), Guard: guard})
	if e != nil {
		service.Close(context.Background())
		return nil, e
	}
	owned, e := newBorrowedHTTP(ctx, leaf)
	if e != nil {
		service.Close(context.Background())
		return nil, e
	}
	return &findingAgentRuntime{service: service, http: owned}, nil
}
func (r *findingAgentRuntime) Close() error {
	if r == nil {
		return nil
	}
	r.http.Close()
	return r.service.Close(context.Background())
}
func dispatchFindingAgents(next http.Handler, owner *findingAgentRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if owner != nil && findingagents.Handles(r.URL.EscapedPath()) {
			owner.http.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
