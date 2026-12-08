package daemon

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"otto/internal/agentpolicy"
	"otto/internal/assistant"
	"otto/internal/assistanthttp"
	"otto/internal/auth"
	"otto/internal/contextengine"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/personalagents"
	"otto/internal/personalagentshttp"
	"otto/internal/personalagentsrepo"
	"otto/internal/sessionmanager"
	"otto/internal/sessiontranscript"
	"otto/internal/state"
)

// These are captured host capabilities, not request data. Memory, delivery,
// notices, Turns, Orchestrator, policy and manager retain their existing owners.
type assistantHostOptions struct {
	Home, BootID     string
	Memory           *memoryRuntime
	Automation       *automationRuntime
	Database         *databaseRuntime
	Policy           *agentpolicy.Service
	Contexts         *contextengine.Engine
	Transcripts      *sessiontranscript.Resolver
	LookupEnv        func(string) (string, bool)
	Isolated         bool
	DeliveryPlanner  personalagents.DeliveryPlannerFunc
	ProactivePlanner personalagents.ProactivePlannerFunc
}
type assistantRuntime struct {
	assistant                 *assistant.Runtime
	engine                    *personalagents.Engine
	assistantHTTP, agentsHTTP http.Handler
	store                     *state.Store
	dir                       string
	ctx                       context.Context
	cancel                    context.CancelFunc
	admission                 sync.Mutex
	closed                    bool
	requests                  sync.WaitGroup
	startup                   sync.Mutex
	started                   bool
	recovered                 bool
	once                      sync.Once
	joined                    chan struct{}
	closeErr                  error
}

func composeAssistant(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, manager *sessionmanager.Manager, bus *events.Bus, o assistantHostOptions) (r *assistantRuntime, err error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || tokens == nil || !tokens.UsesStore(store) || policy.store != store || policy.grants == nil || !policy.grants.UsesStore(store) || manager == nil || bus == nil || !filepath.IsAbs(o.Home) || o.BootID == "" || o.LookupEnv == nil || o.Policy == nil || o.Contexts == nil || o.Transcripts == nil || o.Memory == nil || !o.Memory.available(store) || o.Automation == nil || o.Database == nil || o.Database.assistant == nil || o.Database.assistant.turns == nil || o.Database.orchestrator == nil || o.Database.orchestrator.orchestrator == nil {
		return nil, errors.New("Assistant composition requires actual shared state/auth/grants/manager/bus/Memory/automation/Turns/Orchestrator/policy/context/transcripts and captured home/boot/environment")
	}
	if err = parent.Err(); err != nil {
		return nil, err
	}
	if !manager.DependenciesMatch(store, bus) || !o.Policy.DependenciesMatch(store, bus, o.BootID) || !o.Database.assistant.turns.UsesManager(manager) || !o.Transcripts.DependenciesMatch(store, manager) {
		return nil, errors.New("Assistant authorities must retain the selected Store, Manager, bus and boot identity")
	}
	o.Automation.admission.Lock()
	available := !o.Automation.closed && o.Automation.ctx != nil && o.Automation.ctx.Err() == nil && o.Automation.delivery != nil && o.Automation.delivery.UsesStore(store) && o.Automation.notices != nil
	o.Automation.admission.Unlock()
	if !available {
		return nil, errors.New("Assistant requires live same-state borrowed delivery/notices")
	}
	dir, e := ownedStateDirectory(parent, store)
	if e != nil {
		return nil, e
	}
	if e = refuseValidationOnly(dir); e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(parent)
	r = &assistantRuntime{store: store, dir: dir, ctx: ctx, cancel: cancel, joined: make(chan struct{})}
	ok := false
	owned := r
	defer func() {
		if !ok {
			_ = owned.Close(context.Background())
		}
	}()
	r.engine, e = personalagents.NewEngine(ctx, personalagents.EngineOptions{Store: store, Manager: manager, Turns: o.Database.assistant.turns, Contexts: o.Contexts, Orchestrator: o.Database.orchestrator.orchestrator, Delivery: o.Automation.delivery, Notices: o.Automation.notices, Policy: o.Policy, Events: bus, DataDir: dir, Home: o.Home, LookupEnv: o.LookupEnv, Isolated: o.Isolated, DeliveryPlanner: o.DeliveryPlanner, ProactivePlanner: o.ProactivePlanner})
	if e != nil {
		return nil, e
	}
	r.assistant, e = assistant.NewRuntime(ctx, assistant.RuntimeOptions{Threads: assistant.ThreadOptions{Store: store, Manager: manager, Events: bus, Contexts: o.Contexts, Transcripts: o.Transcripts, DataDir: dir}, Memory: o.Memory.service, Engine: r.engine, Policy: o.Policy, Home: &o.Home})
	if e != nil {
		return nil, e
	}
	resolve := func(request *http.Request) (auth.Context, error) {
		if a, ok := request.Context().Value(resolvedFeatureKey{}).(auth.Context); ok {
			return a, nil
		}
		header := request.Header.Get("Authorization")
		if !strings.HasPrefix(header, "Bearer ") && !strings.HasPrefix(header, "bearer ") {
			return auth.Context{}, core.Error{Kind: core.Unauthorized}
		}
		return tokens.Authenticate(request.Context(), header[7:])
	}
	r.assistantHTTP, e = assistanthttp.New(assistanthttp.Options{Runtime: r.assistant, Resolve: resolve, Policy: assistanthttp.NewPolicy(r.assistant)})
	if e != nil {
		return nil, e
	}
	r.agentsHTTP, e = personalagentshttp.New(personalagentshttp.Options{Agents: personalagentsrepo.New(store), Rooms: personalagentsrepo.NewRooms(store), Engine: r.engine, Manager: manager, AgentPolicy: o.Policy, Events: bus, DataDir: dir, Home: o.Home, BootID: o.BootID, Resolve: resolve, Policy: personalagentshttp.NewPolicy(store, o.Policy)})
	if e != nil {
		return nil, e
	}
	ok = true
	return r, nil
}

// Startup/recovery admission shares the actual HTTP ownership fence so Close
// cancels and joins a blocked SQL scan or a waiter on the serialized phase lock.
func (r *assistantRuntime) beginStartup(parent context.Context) (context.Context, func(), error) {
	if parent == nil {
		return nil, nil, errors.New("Assistant startup requires a lifetime")
	}
	if e := parent.Err(); e != nil {
		return nil, nil, e
	}
	r.admission.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.admission.Unlock()
		return nil, nil, errors.New("Assistant service shutting down")
	}
	r.requests.Add(1)
	r.admission.Unlock()
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	stop := context.AfterFunc(r.ctx, func() { defer close(done); cancel() })
	return ctx, func() {
		if !stop() {
			<-done
		}
		cancel()
		r.requests.Done()
	}, nil
}

// Recover is an explicit old-life phase. It never starts a PersonalAgent or
// Assistant supervisor. A nonfatal source SQL warning completes the one-shot
// phase; cancellation/validation failure does not, so a valid retry is possible.
func (r *assistantRuntime) Recover(parent context.Context) error {
	ctx, done, e := r.beginStartup(parent)
	if e != nil {
		return e
	}
	defer done()
	r.startup.Lock()
	defer r.startup.Unlock()
	return r.recoverLocked(ctx)
}
func (r *assistantRuntime) recoverLocked(ctx context.Context) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	if e := refuseValidationOnly(r.dir); e != nil {
		return e
	}
	if r.recovered {
		return nil
	}
	if _, e := personalagentsrepo.New(r.store).ReapRunning(ctx); e != nil {
		slog.WarnContext(ctx, "personal-agent recovery failed", "error", e)
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	r.recovered = true
	return nil
}

// Source boot awaits recovery before activating producers. Standalone Start
// retains the old behavior by sharing that same one-shot recovery before launch;
// an explicit earlier Recover prevents Start from sweeping newly admitted work.
func (r *assistantRuntime) Start(parent context.Context) error {
	ctx, done, e := r.beginStartup(parent)
	if e != nil {
		return e
	}
	defer done()
	r.startup.Lock()
	defer r.startup.Unlock()
	if e := r.recoverLocked(ctx); e != nil {
		return e
	}
	if r.started {
		return nil
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	if e := r.engine.StartSupervisor(); e != nil {
		return e
	}
	if e := r.assistant.Start(); e != nil {
		_ = r.engine.StopSupervisor(context.Background())
		return e
	}
	r.started = true
	return nil
}

// An unauthenticated, method-rejected or policy-rejected request never transfers
// body ownership. Only the first actual extractor read arms this interrupt.
// Its callback sets the live transport deadline before original Close and is
// joined before the accepted request releases its owner admission.
type assistantBody struct {
	io.ReadCloser
	ctx    context.Context
	writer http.ResponseWriter
	once   sync.Once
	stop   func() bool
	done   chan struct{}
}

func (b *assistantBody) Read(p []byte) (int, error) {
	b.once.Do(func() {
		b.done = make(chan struct{})
		b.stop = context.AfterFunc(b.ctx, func() {
			defer close(b.done)
			_ = http.NewResponseController(b.writer).SetReadDeadline(time.Now())
			_ = b.ReadCloser.Close()
		})
	})
	return b.ReadCloser.Read(p)
}
func (b *assistantBody) join() {
	if b.stop != nil && !b.stop() {
		<-b.done
	}
}
func (r *assistantRuntime) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	r.admission.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.admission.Unlock()
		writeJSON(w, request, 503, core.Problem{Code: "upstream", Message: "upstream: Assistant service shutting down"})
		return
	}
	r.requests.Add(1)
	r.admission.Unlock()
	defer r.requests.Done()
	ctx, cancel := context.WithCancel(request.Context())
	writeDone := make(chan struct{})
	stopWrite := context.AfterFunc(ctx, func() {
		defer close(writeDone)
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now())
	})
	done := make(chan struct{})
	stop := context.AfterFunc(r.ctx, func() { defer close(done); cancel() })
	body := &assistantBody{ReadCloser: request.Body, ctx: ctx, writer: w}
	if request.Body != nil {
		request = request.Clone(ctx)
		request.Body = body
	} else {
		request = request.WithContext(ctx)
	}
	defer func() {
		if !stop() {
			<-done
		}
		body.join()
		if !stopWrite() {
			<-writeDone
		}
		cancel()
	}()
	if assistanthttp.HandlesHTTP(request.URL.EscapedPath()) {
		r.assistantHTTP.ServeHTTP(w, request)
	} else {
		r.agentsHTTP.ServeHTTP(w, request)
	}
}

// Close fences/cancels HTTP and startup, then joins original body callbacks,
// Assistant's scan/thread drivers and the PersonalEngine scheduler/runs. A
// deadline is a failed observation, never permission to close borrowed owners.
func (r *assistantRuntime) Close(ctx context.Context) error {
	if r == nil {
		return nil
	}
	if ctx == nil {
		return errors.New("Assistant Close requires a lifetime")
	}
	r.once.Do(func() {
		r.admission.Lock()
		r.closed = true
		r.cancel()
		r.admission.Unlock()
		go func() {
			r.requests.Wait()
			if r.assistant != nil {
				r.closeErr = r.assistant.Close(context.Background())
			}
			if r.engine != nil {
				if e := r.engine.Close(context.Background()); r.closeErr == nil {
					r.closeErr = e
				}
			}
			close(r.joined)
		}()
	})
	select {
	case <-r.joined:
		return r.closeErr
	default:
	}
	select {
	case <-r.joined:
		return r.closeErr
	case <-ctx.Done():
		return ctx.Err()
	}
}
func dispatchAssistant(next http.Handler, runtime *assistantRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if runtime != nil && (assistanthttp.HandlesHTTP(r.URL.EscapedPath()) || personalagentshttp.HandlesHTTP(r.URL.EscapedPath())) {
			runtime.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
