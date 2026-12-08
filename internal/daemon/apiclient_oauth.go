package daemon

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"otto/internal/access"
	"otto/internal/apiclient"
	"otto/internal/apiclient/oauth"
	"otto/internal/apiclienthttp"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/netguard"
	"otto/internal/secrets"
	"otto/internal/state"
	"sync"
	"time"
)

type apiClientOAuthHostOptions struct{ APIOrigin string }

// OAuth owns accepted callback exchanges and request/body admission. The REST
// executor, credentials, guard, auth policy and Store remain borrowed unchanged.
type apiClientOAuthRuntime struct {
	executor *apiclient.Executor
	service  *oauth.Service
	handler      http.Handler
	edition      apiClientEdition
	disabledHTTP http.Handler
	ctx          context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	closed   bool
	requests sync.WaitGroup
	once     sync.Once
	closeErr error
}

func composeAPIClientOAuth(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, rest *apiClientRuntime, secretStore secrets.SecretStore, guard *netguard.Guard, options apiClientOAuthHostOptions) (owned *apiClientOAuthRuntime, err error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || tokens == nil || policy.store != store || policy.grants == nil || rest == nil || rest.executor == nil || rest.executor.State() != store || nilAPIClientDependency(secretStore) || guard == nil {
		return nil, errors.New("OAuth composition requires actual lifecycle/state/auth/policy, shared REST executor, secrets and guard")
	}
	if err = parent.Err(); err != nil {
		return nil, err
	}
	// This is the listener origin captured by Server, never a browser Host or
	// Forwarded header. Refuse a missing/misconfigured origin rather than guessing.
	origin, e := url.Parse(options.APIOrigin)
	if e != nil || origin == nil || (origin.Scheme != "http" && origin.Scheme != "https") || origin.Hostname() == "" || origin.User != nil || origin.RawQuery != "" || origin.Fragment != "" || (origin.Path != "" && origin.Path != "/") {
		return nil, errors.New("OAuth requires the captured daemon APIOrigin")
	}
	dir, e := ownedStateDirectory(parent, store)
	if e != nil {
		return nil, e
	}
	if e = refuseValidationOnly(dir); e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(parent)
	r := &apiClientOAuthRuntime{ctx: ctx, cancel: cancel, executor: rest.executor, edition: rest.edition, disabledHTTP: rest.disabledHTTP}
	defer func() {
		if err != nil {
			_ = r.Close()
		}
	}()
	if !r.edition.Enabled {
		return r, nil
	}
	r.service, err = oauth.New(oauth.Options{Context: ctx, Store: store, Secrets: secretStore, Guard: guard, BaseURL: options.APIOrigin})
	if err != nil {
		return nil, err
	}
	resolve := func(request *http.Request) (auth.Context, error) {
		actor, ok := request.Context().Value(resolvedFeatureKey{}).(auth.Context)
		if !ok {
			var e error
			actor, e = awsFullAuthContext(tokens)(request)
			if e != nil {
				return actor, e
			}
		}
		if actor.EffectiveUser.ID == "" {
			return actor, core.Error{Kind: core.Unauthorized}
		}
		human := actor.ManagedSessionID == nil && actor.MCPSessionID == nil && !actor.MCPInternal && !actor.MCPOnly && actor.Scope == nil
		read := request.Method == "GET" || request.Method == "HEAD" || request.Method == "OPTIONS"
		*request = *request.WithContext(auth.WithRequestCredential(request.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !read}))
		if actor.MCPOnly {
			return actor, forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
		}
		if e := policy.managedWrite(request, actor); e != nil {
			return actor, e
		}
		return actor, nil
	}
	r.handler, err = apiclienthttp.NewOAuth(apiclienthttp.OAuthOptions{Store: store, Service: r.service, Resolve: resolve, Policy: apiClientHostPolicy{grants: policy.grants, roles: access.NewRoleChecker(store)}})
	if err != nil {
		return nil, err
	}
	return r, nil
}

// The source one-use state capability bypasses bearer resolution only here.
func publicAPIClientOAuth(request *http.Request) bool {
	return (request.Method == "GET" || request.Method == "HEAD") && request.URL.EscapedPath() == "/api/v1/api-client/oauth2/callback"
}
func (r *apiClientOAuthRuntime) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	originalBody, originalWriter := request.Body, w
	if request.Method == "HEAD" {
		w = apiClientHeadWriter{w}
	}
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		writeJSON(w, request, 503, core.Problem{Code: "upstream", Message: "upstream: OAuth service shutting down"})
		return
	}
	r.requests.Add(1)
	r.mu.Unlock()
	defer r.requests.Done()
	ctx, cancel := context.WithCancel(request.Context())
	lifetimeJoined := make(chan struct{})
	stopLifetime := context.AfterFunc(r.ctx, func() { defer close(lifetimeJoined); cancel() })
	interrupted := make(chan struct{})
	stopBody := context.AfterFunc(ctx, func() {
		defer close(interrupted)
		_ = http.NewResponseController(originalWriter).SetReadDeadline(time.Now())
		_ = http.NewResponseController(originalWriter).SetWriteDeadline(time.Now())
		if originalBody != nil {
			_ = originalBody.Close()
		}
	})
	defer func() {
		if !stopLifetime() {
			<-lifetimeJoined
		}
		if !stopBody() {
			<-interrupted
		}
		cancel()
	}()
	if !r.edition.Enabled {
		r.disabledHTTP.ServeHTTP(w, request.WithContext(ctx))
		return
	}
	r.handler.ServeHTTP(w, request.WithContext(ctx))
}
func (r *apiClientOAuthRuntime) Close() error {
	if r == nil {
		return nil
	}
	r.once.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.cancel()
		r.mu.Unlock()
		r.requests.Wait()
		if r.service != nil {
			r.closeErr = r.service.Close(context.Background())
		}
	})
	return r.closeErr
}
func dispatchAPIClientOAuth(next http.Handler, runtime *apiClientOAuthRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if runtime != nil && apiclienthttp.HandlesOAuth(request.URL.EscapedPath()) {
			runtime.ServeHTTP(w, request)
			return
		}
		next.ServeHTTP(w, request)
	})
}
