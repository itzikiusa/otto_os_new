package daemon

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"otto/internal/apiclient"
	"otto/internal/auth"
	"otto/internal/brokers"
	"otto/internal/core"
	"otto/internal/dbviewer"
	"otto/internal/events"
	"otto/internal/improve"
	"otto/internal/meta"
	"otto/internal/proof"
	"otto/internal/providerresolve"
	"otto/internal/reportdelivery"
	"otto/internal/sessionmanager"
	"otto/internal/state"
	"otto/internal/swarmrepo"
	"otto/internal/workflowhttp"
	"otto/internal/workflows"
	"otto/internal/workspaces"
)

// These are captured host facts, never request fields. Git and the registry must
// come from the same application composition as the selected manager and state.
type workflowHostOptions struct {
	Generation      workflows.GenerationAgent
	RetryReplay     workflows.RetryReplayPlanner
	GraphOrder      workflows.GraphOrderPlanner
	Home, APIOrigin string
	Git             daemonGitStore
	GitOptions      daemonGitOptions
	RepoLocator     workflowhttp.RepoLocator
	NeutralGit      bool
	API             *apiclient.Executor
	Agents          *workflows.AgentHost
	Context         *workflows.WorkflowContextHost
	ExecutionGit    *workflows.WorkflowGitHost
	Database        *dbviewer.Service
	Brokers         *brokers.Service
	Channels        *workflows.WorkflowChannelHost
	Reviews         *workflows.WorkflowReviewHost
	Improve         *improve.Engine
	Delivery        *reportdelivery.Service
	Proof           *proof.Service
	Product         *workflows.WorkflowProductHost
	Swarm           *swarmrepo.Repository
}

// Own only workflow admission/driver lifetimes. Usage, manager, state, registry
// and the bus are borrowed; this owner must close before any of them.
type workflowRuntime struct {
	handler        *workflowhttp.Handler
	channelTrigger *workflowhttp.ChannelTrigger
	service        *workflows.Service
	store          *workflows.Store
	triggers       *workflows.TriggersStore
	progress       *workflows.ProgressStore
	usage          *usageRuntime
	ctx            context.Context
	cancel         context.CancelFunc
	admission      sync.Mutex
	closing        bool
	requests       sync.WaitGroup
	once           sync.Once
	done           chan struct{}
}

// Construction neither recovers copied durable rows nor starts automatic trigger
// consumers. Those require explicit boot/adoption policy and separate owners.
func composeWorkflows(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, manager *sessionmanager.Manager, providers *meta.Registry, bus *events.Bus, usage *usageRuntime, options workflowHostOptions) (*workflowRuntime, error) {
	locator := options.RepoLocator
	if locator == nil && !options.NeutralGit && options.Git != nil {
		locator = newDaemonWorkflowRepoLocator(options)
	} else if locator == nil && options.NeutralGit && options.ExecutionGit == nil {
		locator = workflowhttp.NewNeutralRepoLocator()
	}
	if parent == nil || store == nil || tokens == nil || policy.store != store || policy.grants == nil || manager == nil || providers == nil || bus == nil || locator == nil || !filepath.IsAbs(options.Home) || usage == nil || usage.engine == nil || usage.budgets == nil || usage.ctx == nil || usage.ctx.Err() != nil {
		return nil, errors.New("workflow composition requires actual lifetime, state, auth, manager, registry, events, Git, live usage and captured absolute HOME")
	}
	if e := parent.Err(); e != nil {
		return nil, e
	}
	if e := usageOrigin(options.APIOrigin); e != nil {
		return nil, e
	}
	if options.APIOrigin != usage.origin {
		return nil, errors.New("workflow and usage must share the captured API origin")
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
	r := &workflowRuntime{store: workflows.NewStore(store), triggers: workflows.NewTriggersStore(store), progress: workflows.NewProgressStore(store), usage: usage, ctx: ctx, cancel: cancel, done: make(chan struct{})}
	ws := workspaces.New(store)
	r.service, e = workflows.NewService(workflows.ServiceOptions{Store: r.store, Triggers: r.triggers, Progress: r.progress, Workspaces: ws, RetryReplay: options.RetryReplay, GraphOrder: options.GraphOrder, Budget: usage.budgets, Events: bus, DataDir: dir, Lifecycle: ctx, Providers: resolver, API: options.API, Agents: options.Agents, Context: options.Context, Git: options.ExecutionGit, Database: options.Database, Brokers: options.Brokers, Channels: options.Channels, Reviews: options.Reviews, Improve: options.Improve, Delivery: options.Delivery, Proof: options.Proof, Product: options.Product, Swarm: options.Swarm})
	if e != nil {
		cancel()
		return nil, e
	}
	resolve := func(req *http.Request) (auth.Context, error) {
		header := req.Header.Get("Authorization")
		if !strings.HasPrefix(header, "Bearer ") && !strings.HasPrefix(header, "bearer ") {
			return auth.Context{}, core.Error{Kind: core.Unauthorized}
		}
		return tokens.Authenticate(req.Context(), header[7:])
	}
	home := options.Home
	r.handler, e = workflowhttp.New(workflowhttp.Options{Generation: options.Generation, Store: r.store, Triggers: r.triggers, Progress: r.progress, Service: r.service, Workspaces: ws, RepoLocator: locator, Home: &home, DataDir: dir, Events: bus, Resolve: resolve, Policy: workflowhttp.NewPolicy(store)})
	if e != nil {
		cancel()
		r.service.Close()
		return nil, e
	}
	r.channelTrigger, e = workflowhttp.NewChannelTrigger(ctx, r.handler)
	if e != nil {
		cancel()
		r.handler.Close()
		r.service.Close()
		return nil, e
	}
	return r, nil
}

func (r *workflowRuntime) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.admission.Lock()
	if r.closing || r.ctx.Err() != nil {
		r.admission.Unlock()
		writeJSON(w, req, http.StatusServiceUnavailable, core.Problem{Code: "upstream", Message: "upstream: workflow service shutting down"})
		return
	}
	r.requests.Add(1)
	r.admission.Unlock()
	defer r.requests.Done()
	ctx, cancel := context.WithCancel(req.Context())
	interrupted := make(chan struct{})
	stop := context.AfterFunc(r.ctx, func() {
		defer close(interrupted)
		cancel()
		_ = http.NewResponseController(w).SetReadDeadline(time.Now())
		if req.Body != nil {
			_ = req.Body.Close()
		}
	})
	defer func() {
		if !stop() {
			<-interrupted
		}
		cancel()
	}()
	r.handler.ServeHTTP(w, req.WithContext(ctx))
}
func (r *workflowRuntime) Close() {
	if r == nil {
		return
	}
	r.once.Do(func() {
		r.admission.Lock()
		r.closing = true
		r.admission.Unlock()
		r.cancel()
		r.requests.Wait()
		r.channelTrigger.Close()
		r.handler.Close()
		r.service.Close()
		close(r.done)
	})
	<-r.done
}
func dispatchWorkflows(next http.Handler, owner *workflowRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if owner != nil && owner.handler.Handles(r) {
			owner.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
