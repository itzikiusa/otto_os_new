package daemon

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/design/site"
	"otto/internal/designhall"
	"otto/internal/designhallhttp"
	"otto/internal/events"
	"otto/internal/state"
	"sync"
	"time"
)

// Sites borrows Design Hall's existing service, blobs, store and bus. This owner
// only fences, interrupts and joins accepted HTTP work before those parents close.
type sitesRuntime struct {
	service  *designhall.Service
	leaf     *site.Handler
	handler  http.Handler
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	closed   bool
	requests sync.WaitGroup
	once     sync.Once
}

func composeSites(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, bus *events.Bus, design *designHallRuntime) (*sitesRuntime, error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || tokens == nil || !tokens.UsesStore(store) || policy.store != store || policy.grants == nil || !policy.grants.UsesStore(store) || bus == nil || design == nil || design.service == nil || design.service.Store() == nil || design.service.Store().Pool() != store || design.service.Bus() != bus || design.ctx == nil || design.ctx.Err() != nil {
		return nil, errors.New("Site composition requires actual lifetime, same-state authentication/policy/events and live shared Design Hall service")
	}
	if e := parent.Err(); e != nil {
		return nil, e
	}
	dir, e := ownedStateDirectory(parent, store)
	if e != nil {
		return nil, e
	}
	if e = refuseValidationOnly(dir); e != nil {
		return nil, e
	}
	leaf, e := site.New(site.Options{Service: design.service, Resolve: awsFullAuthContext(tokens), Policy: designhallhttp.NewPolicy(store, func(request *http.Request, a auth.Context, _ string) error { return policy.managedWrite(request, a) })})
	if e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(parent)
	return &sitesRuntime{service: design.service, leaf: leaf, handler: leaf, ctx: ctx, cancel: cancel}, nil
}
func (r *sitesRuntime) Close() {
	if r == nil {
		return
	}
	r.once.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.cancel()
		r.mu.Unlock()
		r.requests.Wait()
	})
}
func (r *sitesRuntime) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		writeJSON(w, request, 503, core.Problem{Code: "upstream", Message: "upstream: Site service shutting down"})
		return
	}
	r.requests.Add(1)
	r.mu.Unlock()
	defer r.requests.Done()
	originalBody, originalWriter := request.Body, w
	ctx, cancel := context.WithCancel(request.Context())
	lifetimeDone := make(chan struct{})
	stopLifetime := context.AfterFunc(r.ctx, func() { defer close(lifetimeDone); cancel() })
	interrupted := make(chan struct{})
	stopBody := context.AfterFunc(ctx, func() {
		defer close(interrupted)
		controller := http.NewResponseController(originalWriter)
		now := time.Now()
		_ = controller.SetReadDeadline(now)
		_ = controller.SetWriteDeadline(now)
		if originalBody != nil {
			_ = originalBody.Close()
		}
	})
	defer func() {
		if !stopLifetime() {
			<-lifetimeDone
		}
		if !stopBody() {
			<-interrupted
		}
		cancel()
	}()
	r.handler.ServeHTTP(w, request.WithContext(ctx))
}

func dispatchSites(next http.Handler, runtime *sitesRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if runtime != nil && runtime.leaf.Handles(r) {
			runtime.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Four source templates/method bindings and three implicit HEAD bindings.
var sitesRoutes = []authRoute{
	{"/api/v1/design/artifacts/:id/export", []string{"POST"}},
	{"/api/v1/design/artifacts/:id/preview", []string{"GET", "HEAD"}},
	{"/api/v1/design/artifacts/:id/preview/:page", []string{"GET", "HEAD"}},
	{"/api/v1/design/artifacts/:id/publishes", []string{"GET", "HEAD"}},
}
