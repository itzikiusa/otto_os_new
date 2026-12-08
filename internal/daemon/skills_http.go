package daemon

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/skilleval"
	"otto/internal/skillrepo"
	"otto/internal/skillreview"
	"otto/internal/skillshttp"
	"otto/internal/state"
	"sync"
	"time"
)

// skillsHTTPHostOptions borrows the actual SkillReview and optional Skill Eval
// plus exact source repositories. Nil Eval retains the initial14 bindings.
// Close this HTTP owner before both domains and their shared dependencies.
type skillsHTTPHostOptions struct {
	Review   *skillreview.Runtime
	Eval     *skilleval.Runtime
	Golden   *skillrepo.GoldenTasksRepo
	Matrices *skillrepo.MatricesRepo
	Evals    *skillrepo.EvalsRepo
}
type skillsHTTPRuntime struct {
	handler  *skillshttp.Handler
	resolve  func(*http.Request) (auth.Context, error)
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	closed   bool
	requests sync.WaitGroup
	joined   chan struct{}
}

func composeSkillsHTTP(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, bus *events.Bus, o skillsHTTPHostOptions) (*skillsHTTPRuntime, error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || tokens == nil || !tokens.UsesStore(store) || policy.store != store || policy.grants == nil || !policy.grants.UsesStore(store) || bus == nil || !o.Review.UsesStore(store) || !o.Review.UsesEvents(bus) || !o.Golden.UsesStore(store) || !o.Matrices.UsesStore(store) || !o.Evals.UsesStore(store) {
		return nil, errors.New("Skills HTTP composition requires same actual state/auth/grants/events, SkillReview runtime and golden/matrix/eval repositories")
	}
	if o.Eval != nil && (!o.Eval.UsesStore(store) || !o.Eval.UsesEvents(bus)) {
		return nil, errors.New("Skills HTTP Eval must share the actual selected Store and event bus")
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
	authenticate := awsFullAuthContext(tokens)
	resolve := func(q *http.Request) (auth.Context, error) {
		if a, ok := q.Context().Value(resolvedFeatureKey{}).(auth.Context); ok {
			return a, nil
		}
		return authenticate(q)
	}
	handler, e := skillshttp.New(skillshttp.Options{Store: store, Roles: access.NewRoleChecker(store), Grants: policy.grants, Golden: o.Golden, Matrices: o.Matrices, Evals: o.Evals, Review: o.Review, Eval: o.Eval, Events: bus, Resolve: resolve, Guard: func(q *http.Request, a auth.Context, _ string) error { return policy.managedWrite(q, a) }})
	if e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(parent)
	return &skillsHTTPRuntime{handler: handler, resolve: resolve, ctx: ctx, cancel: cancel, joined: make(chan struct{})}, nil
}

func (r *skillsHTTPRuntime) ServeHTTP(w http.ResponseWriter, q *http.Request) {
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		writeJSON(w, q, 503, core.Problem{Code: "upstream", Message: "upstream: Skills service shutting down"})
		return
	}
	r.requests.Add(1)
	r.mu.Unlock()
	defer r.requests.Done()
	originalBody, originalWriter := q.Body, w
	ctx, cancel := context.WithCancel(q.Context())
	lifetimeDone := make(chan struct{})
	stopLifetime := context.AfterFunc(r.ctx, func() { defer close(lifetimeDone); cancel() })
	interrupted := make(chan struct{})
	stopIO := context.AfterFunc(ctx, func() {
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
		if !stopIO() {
			<-interrupted
		}
		cancel()
	}()
	q = q.WithContext(ctx)
	// Source auth wraps scratch refusal before the feature/typed extractor. Even
	// an authenticated scoped credential cannot expose a forbidden scratch route.
	if !scratchPathAllowed(q.URL.EscapedPath()) {
		if _, e := r.resolve(q); e != nil {
			status, p := core.AsProblem(e)
			writeJSON(w, q, status, p)
			return
		}
		w.WriteHeader(http.StatusNotFound)
		return
	}
	r.handler.ServeHTTP(w, q)
}

// Close fences and cancels HTTP only. A deadline retains the join owner; callers
// must retry joining before releasing Review or its borrowed state/manager/bus.
func (r *skillsHTTPRuntime) Close(ctx context.Context) error {
	if r == nil {
		return nil
	}
	if ctx == nil {
		return errors.New("Skills HTTP close requires lifetime")
	}
	r.mu.Lock()
	if !r.closed {
		r.closed = true
		r.cancel()
		go func() { r.requests.Wait(); close(r.joined) }()
	}
	joined := r.joined
	r.mu.Unlock()
	select {
	case <-joined:
		return nil
	default:
	}
	select {
	case <-joined:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func dispatchSkillsHTTP(next http.Handler, runtime *skillsHTTPRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if runtime != nil && runtime.handler.Handles(q) {
			runtime.ServeHTTP(w, q)
			return
		}
		next.ServeHTTP(w, q)
	})
}
