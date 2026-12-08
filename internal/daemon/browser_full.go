package daemon

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/access"
	"otto/internal/agentrun"
	"otto/internal/auth"
	"otto/internal/browserhttp"
	"otto/internal/browserlive"
	"otto/internal/events"
	"otto/internal/mcprepo"
	"otto/internal/meta"
	"otto/internal/providerresolve"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/state"
	"strings"
)

// Browser's reader/live/assist surfaces share the actual daemon authorities.
// This host creates neither a second session manager nor a second turn runner.
type browserFullOptions struct {
	Manager   *sessionmanager.Manager
	Turns     *agentrun.Service
	Providers *meta.Registry
	Vault     *vaultRuntime
}
type browserFullRuntime struct {
	live    *browserhttp.LiveHandler
	owner   *browserhttp.LiveRuntimeOwner
	assist  *browserhttp.AssistHandler
	proxy   *browserhttp.RootBrowserProxy
	manager *sessionmanager.Manager
	turns   *agentrun.Service
	vault   *vaultRuntime
}

func browserResolve(tokens *auth.Repo) func(*http.Request) (auth.Context, error) {
	return func(r *http.Request) (auth.Context, error) {
		if a, ok := r.Context().Value(resolvedFeatureKey{}).(auth.Context); ok {
			return a, nil
		}
		return awsFullAuthContext(tokens)(r)
	}
}

func composeBrowserFull(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, bus *events.Bus, secretStore secrets.SecretStore, options browserHostOptions, host browserFullOptions) (owned *browserRuntime, err error) {
	if parent == nil || store == nil || host.Manager == nil || !host.Manager.DependenciesMatch(store, bus) || host.Turns == nil || !host.Turns.UsesManager(host.Manager) || host.Providers == nil || !host.Manager.UsesProviders(host.Providers) || host.Vault == nil || host.Vault.engine == nil || host.Vault.engine.Store() == nil || host.Vault.engine.Store().Pool() != store {
		return nil, errors.New("full Browser requires actual shared Manager, Turns, provider registry, Vault and lifetime")
	}
	dir, e := ownedStateDirectory(parent, store)
	if e != nil {
		return nil, e
	}
	if e = refuseValidationOnly(dir); e != nil {
		return nil, e
	}
	lookupValues := map[string]string{}
	for _, entry := range options.Environment {
		if key, value, ok := strings.Cut(entry, "="); ok {
			lookupValues[key] = value
		}
	}
	liveOwner, e := browserhttp.NewLiveRuntimeOwner(browserhttp.LiveOwnerOptions{Store: store, Events: bus, Approvals: mcprepo.NewApprovals(store), Runtime: browserlive.RuntimeOptions{DataDir: dir, Catalog: browserlive.VerifiedStablePins(), SessionOptions: browserlive.SessionOptions{ProjectHistory: options.ProjectHistory}, LookupEnv: func(key string) (string, bool) { v, ok := lookupValues[key]; return v, ok }, ProcessOptions: browserlive.ProcessOptions{CheckURL: func(ctx context.Context, raw string) bool { return options.Guard.CheckURL(ctx, raw) == nil }}}})
	if e != nil {
		return nil, e
	}
	options.Live = liveOwner
	r, e := composeBrowser(parent, store, tokens, policy, bus, secretStore, options)
	if e != nil {
		_ = liveOwner.Shutdown(context.Background())
		return nil, e
	}
	r.full = &browserFullRuntime{owner: liveOwner, manager: host.Manager, turns: host.Turns, vault: host.Vault}
	defer func() {
		if err != nil {
			_ = r.Close()
		}
	}()
	resolve := browserResolve(tokens)
	hostPolicy := browserHostPolicy{policy: policy, roles: access.NewRoleChecker(store)}
	r.full.live, err = browserhttp.NewLiveRoutes(browserhttp.LiveOptions{Store: store, Events: bus, Resolve: resolve, Policy: hostPolicy, Authenticator: tokens, Runtime: liveOwner})
	if err != nil {
		return nil, err
	}
	tickets := browserhttp.NewProxyTickets(nil)
	r.full.proxy, err = browserhttp.NewRootBrowserProxy(browserhttp.RootProxyOptions{Tickets: tickets, Guard: options.Guard})
	if err != nil {
		return nil, err
	}
	providerResolver, e := providerresolve.New(store, host.Providers)
	if e != nil {
		return nil, e
	}
	readerOptions := browserhttp.Options{Store: store, Secrets: secretStore, Events: bus, Resolve: resolve, Policy: hostPolicy, Reader: r.reader, Parser: options.Parser, Guard: options.Guard, Live: liveOwner}
	r.full.assist, err = browserhttp.NewAssistRoutes(browserhttp.AssistOptions{Reader: readerOptions, Sessions: host.Manager, Turns: host.Turns, Providers: providerResolver, Trust: sessionmanager.NewTrustStore(options.Home), Vault: host.Vault.engine, Login: r.reader, DataDir: dir, Tickets: tickets})
	if err != nil {
		return nil, err
	}
	r.handler = http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		// Root socket and single-use proxy authenticate themselves. REST keeps
		// source auth -> scratch -> credential/feature -> extractor ordering.
		if r.full.proxy.Handles(request) {
			r.full.proxy.ServeHTTP(w, request)
			return
		}
		if !r.full.live.HandlesWS(request) {
			a, e := resolve(request)
			if e != nil {
				WriteProblem(w, e)
				return
			}
			if !scratchPathAllowed(request.URL.EscapedPath()) {
				w.WriteHeader(404)
				return
			}
			request = request.WithContext(context.WithValue(request.Context(), resolvedFeatureKey{}, a))
		}
		if r.full.live.Handles(request) {
			r.full.live.ServeHTTP(w, request)
			return
		}
		if r.full.assist.Handles(request) {
			r.full.assist.ServeHTTP(w, request)
			return
		}
		r.routes.ServeHTTP(w, request)
	})
	return r, nil
}

func (r *browserRuntime) handles(request *http.Request) bool {
	if r.routes.Handles(request) {
		return true
	}
	return r.full != nil && (r.full.live != nil && r.full.live.Handles(request) || r.full.assist != nil && r.full.assist.Handles(request) || r.full.proxy != nil && r.full.proxy.Handles(request))
}

func (r *browserFullRuntime) Close() error {
	if r == nil {
		return nil
	}
	if r.live != nil {
		if err := r.live.Close(context.Background()); err != nil {
			return err
		}
	}
	if r.proxy != nil {
		if err := r.proxy.Close(); err != nil {
			return err
		}
	}
	if r.owner != nil {
		return r.owner.Shutdown(context.Background())
	}
	return nil
}
