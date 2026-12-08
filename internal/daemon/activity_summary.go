package daemon

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/access"

	"otto/internal/activityhttp"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/mcp/caller"
	"otto/internal/sessionmanager"
	"otto/internal/state"
	"sync"
	"time"
)

// activitySummaryRuntime owns HTTP admission and cancellation only. It borrows
// the actual Manager/activity repository and must close before that owner.
type activitySummaryRuntime struct {
	manager  *sessionmanager.Manager
	leaf     *activityhttp.Handler
	handler  http.Handler
	resolve  func(*http.Request) (auth.Context, error)
	store    *state.Store
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	closed   bool
	requests sync.WaitGroup
	once     sync.Once
}

func composeActivitySummary(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, manager *sessionmanager.Manager) (*activitySummaryRuntime, error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || !tokens.UsesStore(store) || policy.store != store || !policy.grants.UsesStore(store) || manager == nil || !manager.ActivityRepository().UsesStore(store) {
		return nil, errors.New("Activity summary composition requires same actual session manager activity owner, state, authentication, grants and lifetime")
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
	resolve := activitySummaryResolve(tokens)
	leaf, e := activityhttp.NewSummary(activityhttp.Options{Manager: manager, Store: store, Resolve: resolve, Guard: activitySummaryGuard(policy)})
	if e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(parent)
	return &activitySummaryRuntime{manager: manager, leaf: leaf, handler: leaf, resolve: resolve, store: store, ctx: ctx, cancel: cancel}, nil
}
func activitySummaryResolve(tokens *auth.Repo) func(*http.Request) (auth.Context, error) {
	return func(request *http.Request) (auth.Context, error) {
		a, ok := request.Context().Value(resolvedFeatureKey{}).(auth.Context)
		if !ok {
			var e error
			a, e = awsFullAuthContext(tokens)(request)
			if e != nil {
				return a, e
			}
		}
		if a.EffectiveUser.ID == "" {
			return a, core.Error{Kind: core.Unauthorized}
		}
		human := caller.IsHuman(a)
		read := request.Method == "GET" || request.Method == "HEAD" || request.Method == "OPTIONS"
		*request = *request.WithContext(auth.WithRequestCredential(request.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !read}))
		return a, nil
	}
}
func activitySummaryGuard(policy authRoutePolicy) func(*http.Request, auth.Context, string) error {
	return func(request *http.Request, a auth.Context, pattern string) error {
		if a.MCPOnly {
			return forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
		}
		if e := policy.managedWrite(request, a); e != nil {
			return e
		}
		if a.Scope != nil {
			if a.Scope.OTPPending {
				return forbidden("share requires email-OTP verification")
			}
			return forbidden("share token is scoped to a single session")
		}
		need := access.View
		switch pattern {
		case activityhttp.SummaryPattern:
		case activityhttp.TrailPattern, activityhttp.TasksPattern:
			if request.Method != "GET" {
				need = access.Edit
			}
		default:
			return forbidden("route not permitted")
		}
		return policy.grants.CheckGlobal(request.Context(), a.EffectiveUser, access.Agents, need, "requires agents:"+need.String())
	}
}
func (r *activitySummaryRuntime) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil || !r.manager.ActivityRepository().UsesStore(r.store) {
		r.mu.Unlock()
		writeJSON(w, request, 503, core.Problem{Code: "upstream", Message: "upstream: Activity summary service shutting down"})
		return
	}
	r.requests.Add(1)
	r.mu.Unlock()
	defer r.requests.Done()
	originalBody, originalWriter := request.Body, w
	ctx, cancel := context.WithCancel(request.Context())
	lifetimeDone := make(chan struct{})
	stopLifetime := context.AfterFunc(r.ctx, func() { defer close(lifetimeDone); cancel() })
	bodyDone := make(chan struct{})
	stopBody := context.AfterFunc(ctx, func() {
		defer close(bodyDone)
		_ = http.NewResponseController(originalWriter).SetReadDeadline(time.Now())
		_ = http.NewResponseController(originalWriter).SetWriteDeadline(time.Now())
		if originalBody != nil {
			_ = originalBody.Close()
		}
	})
	defer func() {
		if !stopLifetime() {
			<-lifetimeDone
		}
		if !stopBody() {
			<-bodyDone
		}
		cancel()
	}()
	request = request.WithContext(ctx)
	// Source lib.rs wraps all module routes auth -> scratch -> feature. Scratch
	// refusal is an empty 404 and must precede MCP/share/Product guard replies.
	if !scratchPathAllowed(request.URL.EscapedPath()) {
		if _, e := r.resolve(request); e != nil {
			status, p := core.AsProblem(e)
			writeJSON(w, request, status, p)
			return
		}
		w.WriteHeader(http.StatusNotFound)
		return
	}
	r.handler.ServeHTTP(w, request)
}
func (r *activitySummaryRuntime) Close() error {
	if r == nil {
		return nil
	}
	r.once.Do(func() { r.mu.Lock(); r.closed = true; r.cancel(); r.mu.Unlock(); r.requests.Wait() })
	return nil
}
func dispatchActivitySummary(next http.Handler, runtime *activitySummaryRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if runtime != nil && activityhttp.HandlesSummary(r.URL.EscapedPath()) {
			runtime.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// composeActivityReadRoutes adds only the source trail/task reads and trail
// append to summary. PUT tasks/provider ingest remain unmounted until Proof.
func composeActivityReadRoutes(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, manager *sessionmanager.Manager) (*activitySummaryRuntime, error) {
	r, e := composeActivitySummary(parent, store, tokens, policy, manager)
	if e != nil {
		return nil, e
	}
	leaf, e := activityhttp.NewSessionRoutes(activityhttp.Options{Store: store, Manager: manager, Resolve: r.resolve, Guard: activitySummaryGuard(policy)})
	if e != nil {
		_ = r.Close()
		return nil, e
	}
	r.handler = http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if activityhttp.HandlesSessionRoutes(q.URL.EscapedPath()) {
			leaf.ServeHTTP(w, q)
		} else {
			r.leaf.ServeHTTP(w, q)
		}
	})
	return r, nil
}
func dispatchActivityReads(next http.Handler, runtime *activitySummaryRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if runtime != nil && (activityhttp.HandlesSummary(r.URL.EscapedPath()) || activityhttp.HandlesSessionRoutes(r.URL.EscapedPath())) {
			runtime.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
