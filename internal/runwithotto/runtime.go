package runwithotto

import (
	"context"
	"errors"
	"sync"

	"otto/internal/agentrun"
	"otto/internal/automation"
	"otto/internal/channels"
	"otto/internal/channelsrepo"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/netguard"
	"otto/internal/orchestrator"
	"otto/internal/providerresolve"
	"otto/internal/review"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/usage/budget"
	"otto/internal/workgraph"
	"otto/internal/workspaces"
)

// RuntimeOptions are trusted host-owned services, never job/HTTP fields. The
// runtime borrows them and cannot stand in for an absent agent/review/goal owner.
type RuntimeOptions struct {
	Service       *Service
	Sources       *Sources
	Orchestrator  *orchestrator.Orchestrator
	Turns         *agentrun.Service
	Manager       *sessionmanager.Manager
	Providers     *providerresolve.Resolver
	Reviews       *review.Runtime
	Goals         *automation.GoalService
	Budget        *budget.Service
	Events        *events.Bus
	Workgraph     *workgraph.Service
	Transports    *channels.Transports
	Secrets       secrets.SecretStore
	Notices       *automation.RunNotices
	CallbackGuard *netguard.Guard
}
type Runtime struct {
	o            RuntimeOptions
	ctx          context.Context
	cancel       context.CancelFunc
	stopService  func() bool
	engine       *Engine
	users        *identity.Repo
	workspaces   *workspaces.Repo
	reviews      *review.Repository
	goals        *automation.GoalLoopsRepo
	integrations *channelsrepo.IntegrationsRepo
	mu           sync.Mutex
	closed       bool
	wg           sync.WaitGroup
	once         sync.Once
}

func NewRuntime(parent context.Context, o RuntimeOptions) (*Runtime, error) {
	if parent == nil || o.Service == nil || o.Sources == nil || o.Sources.s != o.Service || o.Orchestrator == nil || o.Turns == nil || o.Manager == nil || o.Providers == nil || o.Reviews == nil || o.Goals == nil || o.Budget == nil || o.Events == nil || o.Workgraph == nil || !o.Transports.Ready() || o.Secrets == nil || o.Notices == nil {
		return nil, errors.New("Run With Otto requires actual shared source, orchestrator, turns, manager, providers, review, goals, budget, events, workgraph, channel/secret and notice services")
	}
	if err := parent.Err(); err != nil {
		return nil, err
	}
	if err := o.Service.ctx.Err(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	db := o.Service.o.Store
	r := &Runtime{o: o, ctx: ctx, cancel: cancel, engine: NewEngine(ctx), users: identity.New(db), workspaces: workspaces.New(db), reviews: review.NewRepository(db), goals: automation.NewGoalLoopsRepo(db), integrations: channelsrepo.NewIntegrationsRepo(db)}
	r.stopService = context.AfterFunc(o.Service.ctx, cancel)
	return r, nil
}
func (r *Runtime) admit(ctx context.Context) (context.Context, func(), error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.ctx.Err() != nil {
		return nil, nil, errors.New("Run With Otto runtime closed")
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	r.wg.Add(1)
	own, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(r.ctx, cancel)
	return own, func() { stop(); cancel(); r.wg.Done() }, nil
}
func (r *Runtime) Close() {
	r.once.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.cancel()
		r.mu.Unlock()
		// Accepted stages retire before reading their final recorded child IDs. The
		// borrowed manager/review/goal owners remain alive during concrete cleanup.
		r.wg.Wait()
		// Snapshot after every admitted claim has retired; cancellation can race
		// a claim between the admission fence and parent token cancellation.
		ids := r.engine.ids()
		cleanup := context.WithoutCancel(r.ctx)
		for _, id := range ids {
			if run, err := r.o.Service.repo.Get(cleanup, id); err == nil {
				r.stopOwnedWork(cleanup, run)
			}
		}
		r.engine.releaseOwned()
		r.stopService()
	})
}
