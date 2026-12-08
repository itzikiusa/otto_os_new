//go:build otto_apiclient_disabled

package daemon

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/apiclient"
	"otto/internal/apiclienthttp"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/netguard"
	"otto/internal/state"
	"sync"
	"time"
)

// apiClientGRPCRuntime is the otto_apiclient_disabled compile-time seam: it
// excludes internal/apiclient/grpc, google.golang.org/grpc, and
// github.com/bufbuild/protocompile from the tagged daemon while preserving
// exact gRPC route matching, auth/workspace-role enforcement, and fail-closed
// 501 feature_disabled responses through the shared disabledHTTP handler.
type apiClientGRPCRuntime struct {
	executor     *apiclient.Executor
	edition      apiClientEdition
	disabledHTTP http.Handler
	ctx          context.Context
	cancel       context.CancelFunc
	mu           sync.Mutex
	closed       bool
	requests     sync.WaitGroup
	once         sync.Once
	closeErr     error
}

func composeAPIClientGRPC(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, rest *apiClientRuntime, guard *netguard.Guard) (owned *apiClientGRPCRuntime, err error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || tokens == nil || policy.store != store || policy.grants == nil || rest == nil || rest.executor == nil || rest.executor.State() != store || rest.disabledHTTP == nil || guard == nil {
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
	return &apiClientGRPCRuntime{
		ctx:          ctx,
		cancel:       cancel,
		executor:     rest.executor,
		edition:      apiClientEdition{Enabled: false},
		disabledHTTP: rest.disabledHTTP,
	}, nil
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
	r.disabledHTTP.ServeHTTP(w, request.WithContext(ctx))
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
