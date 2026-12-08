package daemon

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"otto/internal/telemetryrequest"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"otto/internal/auth"
	"otto/internal/automation"
	"otto/internal/channels"
	"otto/internal/channelsrepo"
	"otto/internal/contextengine"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/meta"
	"otto/internal/providerresolve"
	"otto/internal/reportdelivery"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/skillinline"
	"otto/internal/state"
	"otto/internal/workspaces"
)

// Captured host capabilities, never request fields. Turns, Orchestrator, budget,
// Proof, notifications, workflows and secrets retain their existing owners.
type automationHostOptions struct {
	Home, TempDir string
	Database      *databaseRuntime
	Usage         *usageRuntime
	Proof         *proofRuntime
	Notifications *notificationsRuntime
	Workflows     *workflowRuntime
	Library       *contextengine.Library
	Secrets       secrets.SecretStore
	Transports    *channels.Transports
	// Delivery is optional root-owned sharing. Nil creates an owned standalone sender.
	Delivery           *reportdelivery.Service
	RequireGoalProof   bool
	CadencePreviewer   automation.CadencePreviewFunc
	CadenceTickPlanner automation.CadenceTickPlannerFunc
}

// Construction is inert. Start is an explicit boot/adoption boundary; Close
// joins HTTP and startup admission before shutting down this owner's producers.
type automationRuntime struct {
	transports                         *channels.Transports
	integrations                       *channelsrepo.IntegrationsRepo
	secrets                            secrets.SecretStore
	delivery                           *reportdelivery.Service
	deliveryOwned                      bool
	notices                            *automation.RunNotices
	scheduled                          *automation.ScheduledService
	goals                              *automation.GoalService
	roles                              *automation.GoalRoles
	supervisor                         *automation.ScheduledSupervisor
	scheduledHTTP, goalHTTP            http.Handler
	ctx                                context.Context
	cancel                             context.CancelFunc
	dir                                string
	admission                          sync.Mutex
	closed, started                    bool
	requests                           sync.WaitGroup
	startup                            sync.Mutex
	goalsRecovered, scheduledRecovered bool
	once                               sync.Once
}

func composeAutomation(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, manager *sessionmanager.Manager, providers *meta.Registry, bus *events.Bus, o automationHostOptions) (*automationRuntime, error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || tokens == nil || !tokens.UsesStore(store) || policy.store != store || policy.grants == nil || !policy.grants.UsesStore(store) || manager == nil || providers == nil || bus == nil || !filepath.IsAbs(o.Home) || o.Library == nil || !filepath.IsAbs(o.Library.Root) || nilAPIClientDependency(o.Secrets) || o.Database == nil || o.Database.assistant == nil || o.Database.assistant.turns == nil || o.Database.orchestrator == nil || o.Database.orchestrator.orchestrator == nil || o.Usage == nil || o.Usage.engine == nil || o.Usage.budgets == nil || !o.Usage.budgets.UsesStore(store) || o.Usage.ctx == nil || o.Usage.ctx.Err() != nil || o.Proof == nil || o.Proof.service == nil || o.Proof.service.Repository() == nil || !o.Proof.service.UsesStore(store) || o.Proof.ctx == nil || o.Proof.ctx.Err() != nil || o.Notifications == nil || o.Notifications.service == nil || !o.Notifications.service.UsesStore(store) || o.Notifications.ctx == nil || o.Notifications.ctx.Err() != nil || o.Workflows == nil || o.Workflows.store == nil || !o.Workflows.store.UsesStore(store) || o.Workflows.service == nil || o.Workflows.ctx == nil || o.Workflows.ctx.Err() != nil || o.Workflows.usage != o.Usage {
		return nil, errors.New("automation composition requires actual same-state auth, policy, shared manager/turns/Orchestrator, registry, events, Proof, workflows, notifications, usage, library, secrets and captured HOME")
	}
	if e := parent.Err(); e != nil {
		return nil, e
	}
	temp := o.TempDir
	if temp == "" {
		temp = os.TempDir()
	}
	if !filepath.IsAbs(temp) {
		return nil, errors.New("automation requires an absolute captured temp directory")
	}
	if o.Transports != nil && !o.Transports.Ready() {
		return nil, errors.New("automation requires initialized channel transports")
	}
	if o.Delivery != nil && (o.Transports == nil || !o.Delivery.UsesStore(store) || !o.Delivery.UsesSecrets(o.Secrets) || !o.Delivery.UsesTransports(o.Transports)) {
		return nil, errors.New("automation shared delivery must use the actual selected store, credentials and explicit channel transports")
	}
	dir, e := ownedStateDirectory(parent, store)
	if e != nil {
		return nil, e
	}
	if e = refuseValidationOnly(dir); e != nil {
		return nil, e
	}
	resolver, e := providerresolve.New(store, providers)
	if e != nil {
		return nil, e
	}
	skills, e := skillinline.New(o.Library, o.Home)
	if e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(parent)
	r := &automationRuntime{ctx: ctx, cancel: cancel, dir: dir}
	// Every subsequent constructor is inert, so failure can close the initialized
	// subset without recovery, scheduling, credential reads or agent execution.
	ok := false
	defer func() {
		if !ok {
			r.Close()
		}
	}()
	transports := o.Transports
	if transports == nil {
		transports = channels.NewTransports(channels.TransportOptions{})
	}
	r.transports = transports
	r.integrations = channelsrepo.NewIntegrationsRepo(store)
	r.secrets = o.Secrets
	r.delivery = o.Delivery
	if r.delivery == nil {
		r.delivery, e = reportdelivery.New(ctx, reportdelivery.Options{Store: store, Secrets: o.Secrets, Transports: transports})
		if e != nil {
			return nil, e
		}
		r.deliveryOwned = true
	}
	r.notices, e = automation.NewRunNotices(ctx, automation.RunNoticeOptions{Store: store, Notifications: o.Notifications.service, Events: bus})
	if e != nil {
		return nil, e
	}
	r.scheduled, e = automation.NewScheduledService(ctx, automation.ScheduledOptions{Tasks: automation.NewScheduledTasksRepo(store), Manager: manager, Runs: o.Database.assistant.turns, Providers: resolver, Workspaces: workspaces.New(store), Trust: sessionmanager.NewTrustStore(o.Home), Events: bus, Notices: r.notices, Proof: o.Proof.service, Delivery: r.delivery, DataDir: dir, Workflows: o.Workflows.service, Orchestrator: o.Database.orchestrator.orchestrator, Skills: skills, CadenceTickPlanner: o.CadenceTickPlanner})
	if e != nil {
		return nil, e
	}
	r.roles, e = automation.NewGoalRoles(ctx, automation.GoalRoleOptions{Goals: automation.NewGoalLoopsRepo(store), Manager: manager, Runs: o.Database.assistant.turns, Providers: resolver, Workspaces: workspaces.New(store), Registry: automation.NewGoalRegistry(), ProviderRegistry: providers, TempDir: temp})
	if e != nil {
		return nil, e
	}
	r.goals, e = automation.NewGoalService(ctx, automation.GoalOptions{Roles: r.roles, Proof: o.Proof.service, Events: bus, Notices: r.notices, DataDir: dir, RequireProof: o.RequireGoalProof})
	if e != nil {
		return nil, e
	}
	resolve := func(request *http.Request) (auth.Context, error) {
		if a, ok := request.Context().Value(resolvedFeatureKey{}).(auth.Context); ok {
			return a, nil
		}
		h := request.Header.Get("Authorization")
		if !strings.HasPrefix(h, "Bearer ") && !strings.HasPrefix(h, "bearer ") {
			return auth.Context{}, core.Error{Kind: core.Unauthorized}
		}
		return tokens.Authenticate(request.Context(), h[7:])
	}
	guard := func(request *http.Request, a auth.Context, _ string) error { return policy.managedWrite(request, a) }
	r.scheduledHTTP, e = automation.NewScheduledHTTP(automation.ScheduledHTTPOptions{Service: r.scheduled, Resolve: resolve, Policy: automation.NewScheduledHTTPPolicy(store, guard), CadencePreviewer: o.CadencePreviewer})
	if e != nil {
		return nil, e
	}
	r.goalHTTP, e = automation.NewGoalHTTP(automation.GoalHTTPOptions{Service: r.goals, Budget: o.Usage.budgets, Resolve: resolve, Policy: automation.NewGoalHTTPPolicy(store, guard)})
	if e != nil {
		return nil, e
	}
	ok = true
	return r, nil
}

// RecoverGoals and RecoverScheduled are distinct pre-serving boot steps so the
// global host can settle Swarm between them. Once attempted, a nonfatal source
// SQL failure is logged and consumed: a later Start must not sweep fresh work.
// Cancellation, lifetime/admission and validation-copy failures remain explicit.
func (r *automationRuntime) RecoverGoals(ctx context.Context) error {
	return r.withStartup(ctx, r.recoverGoals)
}
func (r *automationRuntime) RecoverScheduled(ctx context.Context) error {
	return r.withStartup(ctx, r.recoverScheduled)
}
func recoveryResult(ctx, owner context.Context, step string, e error) error {
	if canceled := ctx.Err(); canceled != nil {
		return canceled
	}
	// A child service inherits owner cancellation synchronously, while the
	// startup request observes it via AfterFunc. Its SQL error can arrive before
	// that callback, and domain errors intentionally retain only a string.
	// Read the actual owner too before consuming a nonfatal source warning.
	if canceled := owner.Err(); canceled != nil {
		return canceled
	}
	if errors.Is(e, context.Canceled) || errors.Is(e, context.DeadlineExceeded) {
		return e
	}
	if e != nil {
		slog.Warn(step, "error", e)
	}
	return nil
}

// These internal operations run with startup held, including when Start needs
// the legacy standalone sequence. Calling public recovery while holding it would
// recursively deadlock; all three entries share the same admitted lock boundary.
func (r *automationRuntime) recoverGoals(ctx context.Context) error {
	if r.goalsRecovered {
		return nil
	}
	_, e := r.goals.RecoverInterrupted(ctx)
	if e = recoveryResult(ctx, r.ctx, "goal-loop recovery", e); e != nil {
		return e
	}
	r.goalsRecovered = true
	return nil
}
func (r *automationRuntime) recoverScheduled(ctx context.Context) error {
	if r.scheduledRecovered {
		return nil
	}
	_, _, e := r.scheduled.ReapInterrupted(ctx)
	if e = recoveryResult(ctx, r.ctx, "scheduled tasks: startup recovery failed", e); e != nil {
		return e
	}
	r.scheduledRecovered = true
	return nil
}

// Start neither infers activation from environment nor adopts validation copies.
// Standalone callers retain Goals→Scheduled recovery before producer activation;
// global boot callers can already have settled them at their source positions.
func (r *automationRuntime) Start(ctx context.Context) error {
	return r.withStartup(ctx, func(own context.Context) error {
		if r.started {
			return nil
		}
		if e := r.recoverGoals(own); e != nil {
			return e
		}
		if e := r.recoverScheduled(own); e != nil {
			return e
		}
		if e := own.Err(); e != nil {
			return e
		}
		if e := r.notices.StartListener(r.ctx); e != nil {
			return e
		}
		supervisor, e := r.scheduled.StartSupervisor(r.ctx)
		if e != nil {
			return e
		}
		r.admission.Lock()
		r.supervisor = supervisor
		r.started = true
		r.admission.Unlock()
		return nil
	})
}

// Serialize and own every boot entry, including a canceled database-pool wait.
func (r *automationRuntime) withStartup(ctx context.Context, work func(context.Context) error) error {
	if ctx == nil {
		return errors.New("automation startup requires a lifetime")
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	r.admission.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.admission.Unlock()
		return errors.New("automation service shutting down")
	}
	r.requests.Add(1)
	r.admission.Unlock()
	defer r.requests.Done()
	own, cancel := context.WithCancel(ctx)
	callbackDone := make(chan struct{})
	stop := context.AfterFunc(r.ctx, func() { defer close(callbackDone); cancel() })
	defer func() {
		if !stop() {
			<-callbackDone
		}
		cancel()
	}()
	r.startup.Lock()
	defer r.startup.Unlock()
	if e := own.Err(); e != nil {
		return e
	}
	if e := refuseValidationOnly(r.dir); e != nil {
		return e
	}
	return work(own)
}
func (r *automationRuntime) Close() {
	if r == nil {
		return
	}
	r.once.Do(func() {
		r.admission.Lock()
		r.closed = true
		r.cancel()
		r.admission.Unlock()
		r.requests.Wait()
		if r.supervisor != nil {
			r.supervisor.Close()
		}
		if r.scheduled != nil {
			r.scheduled.Close()
		}
		if r.goals != nil {
			r.goals.Close()
		}
		if r.roles != nil {
			r.roles.Close()
		}
		if r.notices != nil {
			r.notices.Close()
		}
		if r.deliveryOwned && r.delivery != nil {
			r.delivery.Close()
		}
	})
}
func (r *automationRuntime) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	r.admission.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.admission.Unlock()
		writeJSON(w, request, 503, core.Problem{Code: "upstream", Message: "upstream: automation service shutting down"})
		return
	}
	r.requests.Add(1)
	r.admission.Unlock()
	defer r.requests.Done()
	originalBody, originalWriter := request.Body, w
	ctx, cancel := context.WithCancel(request.Context())
	lifetimeDone := make(chan struct{})
	stopLifetime := context.AfterFunc(r.ctx, func() { defer close(lifetimeDone); cancel() })
	interrupted := make(chan struct{})
	stopBody := context.AfterFunc(ctx, func() {
		defer close(interrupted)
		controller := http.NewResponseController(originalWriter)
		_ = controller.SetReadDeadline(time.Now())
		_ = controller.SetWriteDeadline(time.Now())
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
	for _, route := range automationScheduledRoutes {
		if matchedRoute(request.URL.EscapedPath(), route.path) {
			r.scheduledHTTP.ServeHTTP(w, request.WithContext(ctx))
			return
		}
	}
	r.goalHTTP.ServeHTTP(w, request.WithContext(ctx))
}
func dispatchAutomation(next http.Handler, runtime *automationRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if runtime != nil {
			for _, routes := range [][]authRoute{automationScheduledRoutes, automationGoalRoutes} {
				for _, route := range routes {
					if matchedRoute(r.URL.EscapedPath(), route.path) {
						telemetryrequest.SelectedRoute(r, originalSelectedTemplate(route.path))
						runtime.ServeHTTP(w, r)
						return
					}
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

// Source routing inventory: 12 scheduled +14 goal explicit bindings, and eight
// HEAD bindings. All methods on these shapes reach the leaf's source rejection.
var automationScheduledRoutes = []authRoute{
	{"/api/v1/workspaces/:id/scheduled-tasks", []string{"GET", "HEAD", "POST"}},
	{"/api/v1/scheduled-tasks/presets", []string{"GET", "HEAD"}},
	{"/api/v1/scheduled-tasks/preview", []string{"POST"}},
	{"/api/v1/scheduled-tasks/:id", []string{"GET", "HEAD", "PATCH", "DELETE"}},
	{"/api/v1/scheduled-tasks/:id/run", []string{"POST"}},
	{"/api/v1/scheduled-tasks/:id/runs", []string{"GET", "HEAD"}},
	{"/api/v1/scheduled-tasks/:id/convert-to-workflow", []string{"POST"}},
	{"/api/v1/scheduled-tasks/runs/:id/report", []string{"GET", "HEAD"}},
	{"/api/v1/scheduled-tasks/runs/:id/cancel", []string{"POST"}},
}
var automationGoalRoutes = []authRoute{
	{"/api/v1/workspaces/:id/goal-loops", []string{"GET", "HEAD", "POST"}},
	{"/api/v1/workspaces/:id/goal-loops/define", []string{"POST"}},
	{"/api/v1/goal-loops/:id", []string{"GET", "HEAD", "PATCH", "DELETE"}},
	{"/api/v1/goal-loops/:id/start", []string{"POST"}},
	{"/api/v1/goal-loops/:id/pause", []string{"POST"}},
	{"/api/v1/goal-loops/:id/resume", []string{"POST"}},
	{"/api/v1/goal-loops/:id/stop", []string{"POST"}},
	{"/api/v1/goal-loops/:id/iterations/:idx", []string{"GET", "HEAD"}},
	{"/api/v1/goal-loops/:id/criteria/:criterion/verify", []string{"POST"}},
	{"/api/v1/goal-loops/:id/questions/:question/answer", []string{"POST"}},
	{"/api/v1/goal-loops/:id/iterations/:idx/agents/:agent/retry", []string{"POST"}},
}
