package daemon

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/productrepo"
	"otto/internal/state"
	"otto/internal/swarmrepo"
	"otto/internal/telemetryrequest"
	"otto/internal/workgraph"
	"otto/internal/workgraph/artifacts"
	"otto/internal/workgraph/projector"
	"otto/internal/workgraphhttp"
	"strings"
	"sync"
	"time"
)

// Mission Control borrows the exact transcript graph/mirror and the application's
// existing usage/workflow/review owners. Neutral parent DAOs share selected state.
type workgraphHostOptions struct {
	Transcripts      *transcriptRuntime
	Usage            *usageRuntime
	Workflows        *workflowRuntime
	Review           *reviewRuntime
	ReconcileSeconds *uint64
}
type workgraphRuntime struct {
	graph     *workgraph.Service
	mirror    *artifacts.Mirror
	projector *projector.Projector
	handler   http.Handler
	ctx       context.Context
	cancel    context.CancelFunc
	mu        sync.Mutex
	closed    bool
	requests  sync.WaitGroup
	once      sync.Once
}

func composeWorkgraph(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, bus *events.Bus, o workgraphHostOptions) (*workgraphRuntime, error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || tokens == nil || !tokens.UsesStore(store) || policy.store != store || policy.grants == nil || !policy.grants.UsesStore(store) || bus == nil || o.Transcripts == nil || !o.Transcripts.graph.DependenciesMatch(store, bus) || !o.Transcripts.mirror.AvailableFor(o.Transcripts.graph) || !o.Transcripts.projector.ActiveFor(o.Transcripts.graph) || o.Usage == nil || o.Usage.engine == nil || o.Usage.budgets == nil || !o.Usage.budgets.UsesStore(store) || o.Usage.ctx == nil || o.Usage.ctx.Err() != nil || o.Workflows == nil || o.Workflows.store == nil || !o.Workflows.store.UsesStore(store) || o.Workflows.service == nil || o.Workflows.ctx == nil || o.Workflows.ctx.Err() != nil || o.Workflows.usage != o.Usage || o.Review == nil || o.Review.repo == nil || !o.Review.repo.UsesStore(store) || o.Review.runtime == nil || o.Review.runtime.Repository() != o.Review.repo || !o.Review.runtime.UsesEvents(bus) || o.Review.ctx == nil || o.Review.ctx.Err() != nil {
		return nil, errors.New("workgraph composition requires actual same-state auth/policy/events, transcript graph/mirror/subscriber and live shared usage/workflow/review owners")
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
	ctx, cancel := context.WithCancel(parent)
	r := &workgraphRuntime{graph: o.Transcripts.graph, mirror: o.Transcripts.mirror, ctx: ctx, cancel: cancel}
	// The old bounded subscriber must finish before the full subscriber starts.
	// On a later constructor failure the application aborts startup; the borrowed
	// transcript owner still closes its idempotent old handle and unchanged mirror.
	o.Transcripts.projector.Close()
	r.projector, e = projector.New(ctx, projector.Options{Store: store, Service: r.graph, Events: bus, Workflows: o.Workflows.store, Reviews: o.Review.repo, Products: productrepo.New(store), Swarms: swarmrepo.New(store), Usage: o.Usage.engine, ReconcileSeconds: o.ReconcileSeconds})
	if e != nil {
		r.Close()
		return nil, e
	}
	r.handler, e = workgraphhttp.New(workgraphhttp.Options{Service: r.graph, Host: r.projector, Policy: workgraphhttp.NewPolicy(store, func(request *http.Request, a auth.Context, _ string) error { return policy.managedWrite(request, a) }), Resolve: func(request *http.Request) (auth.Context, error) {
		if a, ok := request.Context().Value(resolvedFeatureKey{}).(auth.Context); ok {
			return a, nil
		}
		header := request.Header.Get("Authorization")
		if !strings.HasPrefix(header, "Bearer ") && !strings.HasPrefix(header, "bearer ") {
			return auth.Context{}, core.Error{Kind: core.Unauthorized}
		}
		return tokens.Authenticate(request.Context(), header[7:])
	}})
	if e != nil {
		r.Close()
		return nil, e
	}
	return r, nil
}
func (r *workgraphRuntime) Close() {
	if r == nil {
		return
	}
	r.once.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.cancel()
		r.mu.Unlock()
		r.requests.Wait()
		if r.projector != nil {
			r.projector.Close()
		}
	})
}
func (r *workgraphRuntime) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		writeJSON(w, request, 503, core.Problem{Code: "upstream", Message: "upstream: workgraph service shutting down"})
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
func dispatchWorkgraph(next http.Handler, runtime *workgraphRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if runtime != nil {
			for _, route := range workgraphRoutes {
				if matchedRoute(r.URL.EscapedPath(), route.path) {
					telemetryrequest.SelectedRoute(r, originalSelectedTemplate(route.path))
					runtime.ServeHTTP(w, r)
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

// Eight source templates, nine explicit method bindings and four HEAD bindings.
// Every method on these shapes reaches the leaf's exact method rejection.
var workgraphRoutes = []authRoute{
	{"/api/v1/workspaces/:wid/workgraph/summary", []string{"GET", "HEAD"}},
	{"/api/v1/workspaces/:wid/workgraph/items", []string{"GET", "HEAD"}},
	{"/api/v1/workspaces/:wid/workgraph/graph", []string{"GET", "HEAD"}},
	{"/api/v1/workspaces/:wid/workgraph/items/:id", []string{"GET", "HEAD", "PATCH"}},
	{"/api/v1/workspaces/:wid/workgraph/items/:id/edges", []string{"POST"}},
	{"/api/v1/workspaces/:wid/workgraph/items/:id/approvals", []string{"POST"}},
	{"/api/v1/workspaces/:wid/workgraph/approvals/:id/decide", []string{"POST"}},
	{"/api/v1/workspaces/:wid/workgraph/backfill", []string{"POST"}},
}
