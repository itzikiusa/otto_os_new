package daemon

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"otto/internal/auth"
	"otto/internal/contextengine"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/meta"
	"otto/internal/product"
	"otto/internal/sessionmanager"
	"otto/internal/state"
	"otto/internal/swarm"
	"otto/internal/swarm/control"
	swruntime "otto/internal/swarm/runtime"
	"otto/internal/swarmhttp"
	"otto/internal/swarmrepo"
)

type swarmHostOptions struct {
	PlannerPaths  *product.PlannerPaths
	Repository    *swarmrepo.Repository
	Database      *databaseRuntime
	Automation    *automationRuntime
	Product       *productRuntime
	Usage         *usageRuntime
	Library       *contextengine.Library
	Contexts      *contextengine.Engine
	Git           daemonGitStore
	RepoReader    swarmhttp.RepoReader
	NeutralGit    bool
	Home, TempDir string
	LookupEnv     func(string) (string, bool)
	GitOptions    daemonGitOptions
}

// Swarm owns HTTP/startup admission and its concrete runtime. Every dependency
// below remains borrowed until Close successfully joins all accepted work.
type swarmRuntime struct {
	repo                       *swarmrepo.Repository
	service                    *swarm.Service
	host                       *swruntime.Host
	leaf                       *swarmhttp.Handler
	scheduler                  *swruntime.Scheduler
	resolve                    func(*http.Request) (auth.Context, error)
	dir                        string
	ctx                        context.Context
	cancel                     context.CancelFunc
	mu                         sync.Mutex
	closed, recovered, started bool
	requests                   sync.WaitGroup
	phases                     chan struct{}
	shutdown                   sync.Once
	httpDone                   chan struct{}
}

func composeSwarm(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, manager *sessionmanager.Manager, providers *meta.Registry, bus *events.Bus, o swarmHostOptions) (owned *swarmRuntime, err error) {
	reader := o.RepoReader
	if reader == nil && o.Git != nil {
		reader = newDaemonSwarmRepoReader(store, o.Git)
	} else if reader == nil && o.NeutralGit {
		reader = swarmhttp.NewNeutralRepoReader(store)
	}
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || !tokens.UsesStore(store) || policy.store != store || policy.grants == nil || !policy.grants.UsesStore(store) || !o.Repository.UsesStore(store) || !manager.DependenciesMatch(store, bus) || !manager.UsesProviders(providers) || !manager.UsesHome(o.Home) || !filepath.IsAbs(o.Home) || !filepath.IsAbs(o.TempDir) || o.LookupEnv == nil || o.Library == nil || !o.Contexts.UsesLibrary(o.Library) || reader == nil || !reader.UsesStore(store) || o.Database == nil || o.Database.assistant == nil || !o.Database.assistant.turns.UsesManager(manager) || o.Database.orchestrator == nil || o.Database.orchestrator.orchestrator == nil || o.Product == nil || o.Product.ctx == nil || o.Product.ctx.Err() != nil || !o.Product.repo.UsesStore(store) || !o.Product.service.UsesRepository(o.Product.repo) || o.Usage == nil || o.Usage.ctx == nil || o.Usage.ctx.Err() != nil || o.Usage.engine == nil || !o.Usage.budgets.UsesStore(store) || o.Automation == nil {
		return nil, errors.New("Swarm composition requires the actual selected repository/auth/policy/manager/providers/bus/Turns/Orchestrator/Product/usage/context/Git and captured home/temp/environment")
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
	o.Automation.admission.Lock()
	available := !o.Automation.closed && o.Automation.ctx != nil && o.Automation.ctx.Err() == nil && o.Automation.transports != nil && o.Automation.transports.Ready() && !nilAPIClientDependency(o.Automation.secrets) && o.Automation.delivery != nil && o.Automation.delivery.UsesStore(store) && o.Automation.delivery.UsesSecrets(o.Automation.secrets) && o.Automation.delivery.UsesTransports(o.Automation.transports)
	transports, credentials := o.Automation.transports, o.Automation.secrets
	o.Automation.admission.Unlock()
	if !available {
		return nil, errors.New("Swarm requires live actual shared automation transports and credentials")
	}
	ctx, cancel := context.WithCancel(parent)
	r := &swarmRuntime{repo: o.Repository, dir: dir, ctx: ctx, cancel: cancel, phases: make(chan struct{}, 1), httpDone: make(chan struct{})}
	ok := false
	defer func() {
		if !ok {
			_ = r.Close(context.Background())
		}
	}()
	controls := control.New()
	r.service, e = swarm.NewService(swarm.ServiceOptions{Store: store, Repository: o.Repository, Control: controls, Home: &o.Home})
	if e != nil {
		return nil, e
	}
	r.host, e = swruntime.NewHost(ctx, newDaemonSwarmRuntimeHostOptions(store, o, r.service, controls, manager, providers, bus, credentials, transports, dir))
	if e != nil {
		return nil, e
	}
	r.resolve = func(request *http.Request) (auth.Context, error) {
		if a, ok := request.Context().Value(resolvedFeatureKey{}).(auth.Context); ok {
			if a.EffectiveUser.ID == "" {
				return a, core.Error{Kind: core.Unauthorized}
			}
			return a, nil
		}
		return awsFullAuthContext(tokens)(request)
	}
	r.leaf, e = swarmhttp.New(swarmhttp.Options{Runtime: r.host, Auth: tokens, Product: o.Product.service, RepoReader: reader, Resolve: r.resolve, Guard: func(request *http.Request, a auth.Context, _ string) error { return policy.managedWrite(request, a) }})
	if e != nil {
		return nil, e
	}
	ok = true
	return r, nil
}
func (r *swarmRuntime) enterPhase(parent context.Context) (context.Context, func(), error) {
	if parent == nil {
		return nil, nil, errors.New("Swarm startup requires a lifetime")
	}
	if e := parent.Err(); e != nil {
		return nil, nil, e
	}
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		return nil, nil, errors.New("Swarm service shutting down")
	}
	r.requests.Add(1)
	r.mu.Unlock()
	ctx, cancel := context.WithCancel(r.ctx)
	done := make(chan struct{})
	stop := context.AfterFunc(parent, func() { defer close(done); cancel() })
	release := func() {
		if !stop() {
			<-done
		}
		cancel()
		r.requests.Done()
	}
	select {
	case r.phases <- struct{}{}:
	case <-ctx.Done():
		release()
		return nil, nil, ctx.Err()
	}
	if e := ctx.Err(); e != nil {
		<-r.phases
		release()
		return nil, nil, e
	}
	return ctx, func() { <-r.phases; release() }, nil
}
func (r *swarmRuntime) recover(ctx context.Context) error {
	if e := refuseValidationOnly(r.dir); e != nil {
		return e
	}
	if r.recovered {
		return nil
	}
	_, e := r.repo.FailRunning(ctx, "Interrupted by a daemon restart — the coordinator will re-run the task.")
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if e != nil {
		slog.Warn("swarm recovery", "error", e)
	}
	r.recovered = true
	return nil
}
func (r *swarmRuntime) Recover(parent context.Context) error {
	ctx, release, e := r.enterPhase(parent)
	if e != nil {
		return e
	}
	defer release()
	return r.recover(ctx)
}
func (r *swarmRuntime) Start(parent context.Context) error {
	ctx, release, e := r.enterPhase(parent)
	if e != nil {
		return e
	}
	defer release()
	if e = r.recover(ctx); e != nil {
		return e
	}
	if r.started {
		return nil
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	if r.scheduler == nil {
		r.scheduler, e = r.host.StartScheduler()
		if e != nil {
			return e
		}
	}
	active, e := r.repo.ListAllActiveSwarms(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if e != nil {
		slog.Warn("swarm resume active coordinators", "error", e)
	} else {
		for _, row := range active {
			r.host.StartCoordinator(row.ID)
		}
	}
	r.started = true
	return nil
}

// A canceled authentication response must not close an unread body. This lazy
// read marker also closes the race between cancellation and the first Read:
// cancellation happens before the callback observes the marker, and a later
// first Read checks that same canceled context before touching the transport.
type swarmRequestBody struct {
	io.ReadCloser
	ctx     context.Context
	reading atomic.Bool
}

func (b *swarmRequestBody) Read(p []byte) (int, error) {
	b.reading.Store(true)
	if e := b.ctx.Err(); e != nil {
		return 0, e
	}
	return b.ReadCloser.Read(p)
}
func (r *swarmRuntime) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		writeJSON(w, request, 503, core.Problem{Code: "upstream", Message: "upstream: Swarm service shutting down"})
		return
	}
	r.requests.Add(1)
	r.mu.Unlock()
	defer r.requests.Done()
	ctx, cancel := context.WithCancel(request.Context())
	originalBody, originalWriter := request.Body, w
	var body *swarmRequestBody
	if originalBody != nil {
		body = &swarmRequestBody{ReadCloser: originalBody, ctx: ctx}
		request = request.Clone(ctx)
		request.Body = body
	} else {
		request = request.WithContext(ctx)
	}
	lifetimeDone, bodyDone := make(chan struct{}), make(chan struct{})
	stopLifetime := context.AfterFunc(r.ctx, func() { defer close(lifetimeDone); cancel() })
	stopBody := context.AfterFunc(ctx, func() {
		defer close(bodyDone)
		_ = http.NewResponseController(originalWriter).SetReadDeadline(time.Now())
		_ = http.NewResponseController(originalWriter).SetWriteDeadline(time.Now())
		if body != nil && body.reading.Load() {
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
	if !swarmhttp.IsPublicHTTP(request.URL.EscapedPath()) && !scratchPathAllowed(request.URL.EscapedPath()) {
		if _, e := r.resolve(request); e != nil {
			status, p := core.AsProblem(e)
			writeJSON(w, request, status, p)
			return
		}
		w.WriteHeader(404)
		return
	}
	r.leaf.ServeHTTP(w, request)
}
func (r *swarmRuntime) Close(ctx context.Context) error {
	if r == nil {
		return nil
	}
	r.shutdown.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.cancel()
		r.mu.Unlock()
		go func() { r.requests.Wait(); close(r.httpDone) }()
	})
	var e error
	select {
	case <-r.httpDone:
	case <-ctx.Done():
		e = ctx.Err()
	}
	if r.host != nil {
		return errors.Join(e, r.host.CloseContext(ctx))
	}
	return e
}
func dispatchSwarm(next http.Handler, owner *swarmRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if owner.leaf.Handles(r) {
			owner.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
