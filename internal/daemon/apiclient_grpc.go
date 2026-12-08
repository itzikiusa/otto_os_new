//go:build !otto_apiclient_disabled

package daemon

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/access"
	"otto/internal/apiclient"
	grpcclient "otto/internal/apiclient/grpc"
	"otto/internal/apiclienthttp"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/netguard"
	"otto/internal/state"
	"sync"
	"time"
)

// apiClientGRPCRuntime owns one concrete dynamic gRPC engine and HTTP admission.
// It borrows the exact REST executor/Store/SecretStore/guard; close it before
// retiring the REST runtime. There is no second credential/environment cache.
type apiClientGRPCRuntime struct {
	executor *apiclient.Executor
	engine   *grpcclient.Engine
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

func composeAPIClientGRPC(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, rest *apiClientRuntime, guard *netguard.Guard) (owned *apiClientGRPCRuntime, err error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || tokens == nil || policy.store != store || policy.grants == nil || rest == nil || rest.executor == nil || rest.executor.State() != store || guard == nil {
		return nil, errors.New("gRPC composition requires actual lifecycle/state/auth/policy, shared REST executor and guard")
	}
	if err = parent.Err(); err != nil {
		return nil, err
	}
	dir, err := ownedStateDirectory(parent, store)
	if err != nil {
		return nil, err
	}
	if err = refuseValidationOnly(dir); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	r := &apiClientGRPCRuntime{ctx: ctx, cancel: cancel, executor: rest.executor, edition: rest.edition, disabledHTTP: rest.disabledHTTP}
	defer func() {
		if err != nil {
			_ = r.Close()
		}
	}()
	if !r.edition.Enabled {
		return r, nil
	}
	r.engine, err = grpcclient.New(grpcclient.Options{Guard: guard})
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
		// Source central managed read-only admission precedes share/grants/body.
		if e := policy.managedWrite(request, actor); e != nil {
			return actor, e
		}
		return actor, nil
	}
	r.handler, err = apiclienthttp.NewGRPC(apiclienthttp.GRPCOptions{Store: store, Executor: r.executor, Engine: r.engine, Resolve: resolve, Policy: apiClientHostPolicy{grants: policy.grants, roles: access.NewRoleChecker(store)}})
	if err != nil {
		return nil, err
	}
	return r, nil
}
func (r *apiClientGRPCRuntime) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	originalBody, originalWriter := request.Body, w
	if request.Method == "HEAD" {
		w = apiClientHeadWriter{w}
	}
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		writeJSON(w, request, 503, core.Problem{Code: "upstream", Message: "upstream: gRPC service shutting down"})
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
func (r *apiClientGRPCRuntime) Close() error {
	if r == nil {
		return nil
	}
	r.once.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.cancel()
		r.mu.Unlock()
		r.requests.Wait()
		if r.engine != nil {
			r.closeErr = r.engine.Close()
		}
	})
	return r.closeErr
}
func dispatchAPIClientGRPC(next http.Handler, runtime *apiClientGRPCRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if runtime != nil && apiclienthttp.HandlesGRPC(r.URL.EscapedPath()) {
			runtime.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
