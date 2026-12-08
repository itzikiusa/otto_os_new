package daemon

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/telemetryrequest"
	"sync"

	"otto/internal/auth"
	"otto/internal/channels"
	"otto/internal/events"
	"otto/internal/meta"
	"otto/internal/providerresolve"
	"otto/internal/runwithotto"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/state"
	"otto/internal/workgraph"
)

// Host-owned dependencies are borrowed from their existing owners; no second
// agent runner, Proof/Memory instance, issue client pool or work graph is made.
type runHostOptions struct {
	Database   *databaseRuntime
	Proof      *proofRuntime
	Issues     *issuesRuntime
	Usage      *usageRuntime
	Review     *reviewRuntime
	Automation *automationRuntime
	Graph      *workgraph.Service
	Secrets    secrets.SecretStore
	Transports *channels.Transports
	GitOptions daemonGitOptions
}
type runRuntime struct {
	service                    *runwithotto.Service
	runtime                    *runwithotto.Runtime
	handler                    *runwithotto.HTTPHandler
	handlerAuth                func(*http.Request) (auth.Context, error)
	supervisor                 *runwithotto.Supervisor
	secrets                    secrets.SecretStore
	store                      *state.Store
	ctx                        context.Context
	cancel                     context.CancelFunc
	dir                        string
	admission                  sync.Mutex
	startup                    sync.Mutex
	requests                   sync.WaitGroup
	closed, started, recovered bool
	once                       sync.Once
}

func composeRunWithOtto(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, manager *sessionmanager.Manager, providers *meta.Registry, bus *events.Bus, o runHostOptions) (*runRuntime, error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || tokens == nil || !tokens.UsesStore(store) || policy.store != store || policy.grants == nil || !policy.grants.UsesStore(store) || manager == nil || !manager.DependenciesMatch(store, bus) || providers == nil || bus == nil || o.Graph == nil || !o.Graph.DependenciesMatch(store, bus) || nilAPIClientDependency(o.Secrets) || o.Database == nil || o.Database.assistant == nil || o.Database.assistant.turns == nil || !o.Database.assistant.turns.UsesManager(manager) || o.Database.orchestrator == nil || o.Database.orchestrator.orchestrator == nil || o.Proof == nil || o.Proof.service == nil || !o.Proof.service.UsesStore(store) || o.Proof.ctx == nil || o.Proof.ctx.Err() != nil || o.Issues == nil || o.Issues.repo == nil || o.Issues.clients == nil || o.Issues.ctx == nil || o.Issues.ctx.Err() != nil || o.Usage == nil || o.Usage.budgets == nil || !o.Usage.budgets.UsesStore(store) || o.Usage.ctx == nil || o.Usage.ctx.Err() != nil || o.Review == nil || o.Review.runtime == nil || !o.Review.runtime.UsesStore(store) || !o.Review.runtime.UsesEvents(bus) || o.Review.ctx == nil || o.Review.ctx.Err() != nil || o.Automation == nil || o.Automation.goals == nil || o.Automation.notices == nil || o.Automation.delivery == nil || !o.Automation.delivery.UsesStore(store) || o.Automation.ctx == nil || o.Automation.ctx.Err() != nil || !o.Transports.Ready() || o.Transports != o.Automation.transports {
		return nil, errors.New("Run With Otto composition requires actual same-state auth, manager, events, work graph, shared turns/Orchestrator, Proof, Issues, Review, Goals/notices, usage, transports and secrets")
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
	resolver, e := providerresolve.New(store, providers)
	if e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(parent)
	r := &runRuntime{store: store, secrets: o.Secrets, ctx: ctx, cancel: cancel, dir: dir}
	ok := false
	defer func() {
		if !ok {
			r.Close()
		}
	}()
	r.service, e = runwithotto.New(newDaemonRunWithOttoOptions(store, o.Proof.service, o.Secrets, dir, ctx, o))
	if e != nil {
		return nil, e
	}
	sources, e := runwithotto.NewSources(runwithotto.SourcesOptions{Service: r.service, Clients: o.Issues.clients})
	if e != nil {
		return nil, e
	}
	r.runtime, e = runwithotto.NewRuntime(ctx, runwithotto.RuntimeOptions{Service: r.service, Sources: sources, Orchestrator: o.Database.orchestrator.orchestrator, Turns: o.Database.assistant.turns, Manager: manager, Providers: resolver, Reviews: o.Review.runtime, Goals: o.Automation.goals, Budget: o.Usage.budgets, Events: bus, Workgraph: o.Graph, Transports: o.Transports, Secrets: o.Secrets, Notices: o.Automation.notices})
	if e != nil {
		return nil, e
	}
	r.handlerAuth = runHostResolve(tokens)
	r.handler, e = runwithotto.NewHTTP(runwithotto.HTTPOptions{Runtime: r.runtime, Resolve: r.handlerAuth, Guard: runHostGuard(policy)})
	if e != nil {
		return nil, e
	}
	ok = true
	return r, nil
}

// Recover performs source critical recovery without exposing HTTP or starting
// any resumption producer. Boot calls it before restoring session processes.
// Completion is retained only after successful recovery; cancellation/failure
// remains retryable and is joined by the same owner admission as Start.
func (r *runRuntime) Recover(ctx context.Context) error {
	return r.start(ctx, false)
}

// Start retains standalone behavior: recover first when necessary, then own
// the existing immediate/30-second supervisor exactly once.
func (r *runRuntime) Start(ctx context.Context) error {
	return r.start(ctx, true)
}
func (r *runRuntime) start(ctx context.Context, activate bool) error {
	if r == nil || ctx == nil {
		return errors.New("Run startup requires owner and lifetime")
	}
	r.admission.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.admission.Unlock()
		return errors.New("Run service shutting down")
	}
	r.requests.Add(1)
	r.admission.Unlock()
	defer r.requests.Done()
	own, cancel := context.WithCancel(ctx)
	interrupted := make(chan struct{})
	stop := context.AfterFunc(r.ctx, func() { defer close(interrupted); cancel() })
	defer func() {
		if !stop() {
			<-interrupted
		}
		cancel()
	}()
	r.startup.Lock()
	defer r.startup.Unlock()
	if e := own.Err(); e != nil {
		return e
	}
	if e := r.ctx.Err(); e != nil {
		return e
	}
	if e := refuseValidationOnly(r.dir); e != nil {
		return e
	}
	r.admission.Lock()
	recovered, started := r.recovered, r.started
	r.admission.Unlock()
	if !recovered {
		if e := r.runtime.RecoverInterrupted(own); e != nil {
			if own.Err() != nil {
				return own.Err()
			}
			// Runtime observes the owner independently; its DB wait can finish before
			// our cancellation callback has propagated to this operation's context.
			if r.ctx.Err() != nil {
				return r.ctx.Err()
			}
			return e
		}
		if e := own.Err(); e != nil {
			return e
		}
		if e := r.ctx.Err(); e != nil {
			return e
		}
		r.admission.Lock()
		r.recovered = true
		r.admission.Unlock()
	}
	if !activate || started {
		return nil
	}
	if e := own.Err(); e != nil {
		return e
	}
	if e := r.ctx.Err(); e != nil {
		return e
	}
	supervisor, e := r.runtime.StartSupervisor()
	if e != nil {
		return e
	}
	r.admission.Lock()
	r.supervisor = supervisor
	r.started = true
	r.admission.Unlock()
	return nil
}
func (r *runRuntime) Close() {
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
		if r.runtime != nil {
			r.runtime.Close()
		}
		if r.service != nil {
			r.service.Close()
		}
	})
}

// Created after Channels composition, breaking the real receiving-bridge Run
// dependency cycle. A nil bridge retains source onboarding (503 after key/JSON).
func (r *runRuntime) PublicHandler(bridge *channels.Bridge) (http.Handler, error) {
	if bridge != nil && !bridge.UsesStore(r.store) {
		return nil, errors.New("Run webhook bridge must use the selected state")
	}
	leaf, e := runwithotto.NewRunWebhook(runwithotto.RunWebhookOptions{Runtime: r.runtime, Secrets: r.secrets, Bridge: bridge})
	if e != nil {
		return nil, e
	}
	return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if pattern := leaf.MatchedTemplate(q); pattern != "" {
			telemetryrequest.SelectedRoute(q, pattern)
		}
		r.serve(w, q, leaf)
	}), nil
}
func dispatchRunWithOtto(next http.Handler, r *runRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if r != nil {
			if pattern := r.handler.MatchedTemplate(q); pattern != "" {
				telemetryrequest.SelectedRoute(q, pattern)
				r.ServeHTTP(w, q)
				return
			}
		}
		next.ServeHTTP(w, q)
	})
}
