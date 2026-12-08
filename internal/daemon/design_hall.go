package daemon

import (
	"context"
	"errors"
	"net/http"
	"os"
	"sync"
	"time"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/designhall"
	"otto/internal/designhallhttp"
	"otto/internal/events"
	"otto/internal/state"
)

// designHallRuntime owns HTTP admission and its cancellation callbacks. The
// concrete service owns no workers; Store and Bus remain borrowed and must stay
// open until Close has joined every admitted body/publication/callback.
type designHallRuntime struct {
	service        *designhall.Service
	assist         *designAssistRuntime
	closeErr       error
	handler        http.Handler
	leaf           *designhallhttp.Handler
	ctx            context.Context
	cancel         context.CancelFunc
	admission      sync.Mutex
	closed         bool
	requests       sync.WaitGroup
	once           sync.Once
	startupStarted bool
	backgroundWork sync.WaitGroup
	startupImport  func(context.Context)
	startupDone    chan struct{}
	retention      *designRetention
}

func composeDesignHall(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, bus *events.Bus, environment ...[]string) (*designHallRuntime, error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || tokens == nil || policy.store != store || policy.grants == nil || bus == nil {
		return nil, errors.New("Design Hall composition requires actual lifetime, owned state, authentication, policy and events")
	}
	if e := parent.Err(); e != nil {
		return nil, e
	}
	dir, e := ownedStateDirectory(parent, store)
	if e != nil {
		return nil, e
	}
	// Check the explicit migration marker before FTS DDL, blob/working-copy
	// construction or any other Design activation in direct helper composition.
	if e = refuseValidationOnly(dir); e != nil {
		return nil, e
	}
	repo := designhall.NewStore(store)
	// Source FTS creation/backfill and legacy mirroring activate only through
	// Start, after complete selected-profile composition and recovery.
	service := designhall.NewService(repo, dir, bus)
	leaf, e := designhallhttp.New(designhallhttp.Options{Service: service, Resolve: awsFullAuthContext(tokens), Policy: designhallhttp.NewPolicy(store, func(req *http.Request, a auth.Context, _ string) error { return policy.managedWrite(req, a) }), Validator: designhallhttp.ProductionValidator{}})
	if e != nil {
		return nil, e
	}
	capturedEnvironment := os.Environ()
	if len(environment) > 0 {
		capturedEnvironment = environment[0]
	}
	retention := newDesignRetention(service, captureDesignRetentionConfig(capturedEnvironment))
	ctx, cancel := context.WithCancel(parent)
	return &designHallRuntime{service: service, handler: leaf, leaf: leaf, ctx: ctx, cancel: cancel, startupImport: service.StartupImport, retention: retention}, nil
}

func (r *designHallRuntime) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	r.admission.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.admission.Unlock()
		writeJSON(w, request, 503, core.Problem{Code: "upstream", Message: "upstream: Design Hall service shutting down"})
		return
	}
	r.requests.Add(1)
	r.admission.Unlock()
	defer r.requests.Done()
	// Capture the real transport before downstream extractors/wrappers. A
	// cancellation bridge must close that original body, never a replacement.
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
	r.handler.ServeHTTP(w, request.WithContext(ctx))
}

func (r *designHallRuntime) Close() error {
	if r == nil {
		return nil
	}
	r.once.Do(func() {
		r.admission.Lock()
		r.closed = true
		r.cancel()
		assist := r.assist
		r.admission.Unlock()
		r.requests.Wait()
		r.backgroundWork.Wait()
		if assist != nil {
			r.closeErr = assist.Close(context.Background())
		}
	})
	return r.closeErr
}

// Only implemented source templates are dispatched. Unknown family surfaces
// are left to the real application fallback; this helper invents no endpoints.
func dispatchDesignHall(next http.Handler, runtime *designHallRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if runtime != nil && runtime.handles(r) {
			runtime.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Start mirrors the source boot hook: the import runs in the background and
// logs its own failures. Constructors and validation requests remain inert.
// The importer borrows only this selected profile's actual Service/Store/Bus.
func (r *designHallRuntime) Start(ctx context.Context) error {
	if r == nil || ctx == nil {
		return errors.New("Design startup requires an owner and lifetime")
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	r.admission.Lock()
	defer r.admission.Unlock()
	if r.closed || r.ctx.Err() != nil {
		return errors.New("Design Hall service shutting down")
	}
	if e := refuseValidationOnly(r.service.DataDir()); e != nil {
		return e
	}
	if r.startupStarted {
		return nil
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	if r.startupImport == nil {
		return errors.New("Design startup requires the actual importer")
	}
	r.startupStarted = true
	r.startupDone = make(chan struct{})
	r.backgroundWork.Add(1)
	run, done := r.startupImport, r.startupDone
	go func() { defer r.backgroundWork.Done(); defer close(done); run(r.ctx) }()
	r.retention.start(r.ctx, &r.backgroundWork)
	return nil
}
