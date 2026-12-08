package workflows

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"otto/internal/apiclient"
	"otto/internal/brokers"
	"otto/internal/core"
	"otto/internal/dbviewer"
	"otto/internal/events"
	"otto/internal/improve"
	"otto/internal/netguard"
	"otto/internal/proof"
	"otto/internal/providerresolve"
	"otto/internal/reportdelivery"
	"otto/internal/swarmrepo"
	"otto/internal/telemetry"
	"otto/internal/usage/budget"
	"otto/internal/workspaces"
	"reflect"
	"sync"
	"sync/atomic"
)

// BudgetChecker is structurally implemented by the real usage budget service.
// Its Blocked, Exceeded and unavailable Reason remain distinct. Pure nodes do
// not consult spend; budget_gate requires the actual usage budget service.
type BudgetChecker interface {
	CheckBudget(context.Context, string, string) budget.Verdict
}
type RetryReplayPlanner func(context.Context, Graph, string) ([]string, bool)

type GraphOrderPlanner func(context.Context, Graph) ([]string, bool)

type ServiceOptions struct {
	GraphOrder      GraphOrderPlanner
	RetryReplay     RetryReplayPlanner
	Store           *Store
	Triggers        *TriggersStore
	Progress        *ProgressStore
	Workspaces      *workspaces.Repo
	Budget          BudgetChecker
	Events          *events.Bus
	DataDir         string
	Lifecycle       context.Context
	MaxParallelRuns int
	Providers       *providerresolve.Resolver
	Clock           Clock
	// HTTPGuard is trusted host network plumbing; nil preserves production SSRF policy.
	HTTPGuard *netguard.Guard
	// API borrows the one actual API-client executor, closed by its host after workflows.
	API *apiclient.Executor
	// Database borrows the actual Database Explorer service; its host closes it after workflows.
	Database *dbviewer.Service
	// Brokers borrows the actual broker service and its owned client generations.
	Brokers  *brokers.Service
	Channels *WorkflowChannelHost
	Reviews  *WorkflowReviewHost
	// Improve borrows the actual shared engine; its host closes it after workflows.
	Improve *improve.Engine
	// Delivery borrows the root shared sender, closed only after workflow calls join.
	Delivery *reportdelivery.Service
	// Proof borrows the actual selected-store evidence service and event bus.
	Proof   *proof.Service
	Product *WorkflowProductHost
	Swarm   *swarmrepo.Repository
	Agents  *AgentHost
	Context *WorkflowContextHost
	Git     *WorkflowGitHost
	GitHost GitExecutionHost
}
type StartRequest struct {
	WorkflowID, WorkspaceID string
	CreatedBy               *string
	Input                   json.RawMessage
	Scope                   RunScope
	IfIdle                  bool
	Observation             *telemetry.DeferredSpan
	// ValidatedVersion binds a manual request to the definition checked by its handler.
	ValidatedVersion *int64
}

// RunVersionConflict reports that the definition reviewed for admission has changed.
func RunVersionConflict() error {
	return conflict("The workflow changed. Reload and review it before running.")
}

type RetryRequest struct {
	RunID, NodeID             string
	IncludeDownstream, Replay bool
	Actor                     *string
}
type Service struct {
	orphanSwept     atomic.Uint64
	orphanStarted   bool
	o               ServiceOptions
	ctx             context.Context
	stop            context.CancelFunc
	mu              sync.Mutex
	closed          bool
	queue           []string
	observations    map[string]*telemetry.DeferredSpan
	owned           map[string]bool
	active          map[string]context.CancelFunc
	skips           map[string]string
	skipSteps       map[string]*skipStep
	wake            chan struct{}
	workers         sync.WaitGroup
	closeOnce       sync.Once
	admissions      sync.WaitGroup
	admitting       int
	recoveryMu      sync.Mutex
	gitCleanupMu    sync.Mutex
	drivers         sync.WaitGroup
	activeCount     int
	permits         map[string]bool
	parked          map[string]bool
	waiters         map[string]*permitWaiter
	budgets         map[string]*activeBudget
	approvalWaiters map[string]approvalWake
}

func nilInterface(v any) bool {
	if v == nil {
		return true
	}
	r := reflect.ValueOf(v)
	switch r.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Func, reflect.Chan, reflect.Slice:
		return r.IsNil()
	}
	return false
}
func NewService(o ServiceOptions) (*Service, error) {
	if o.Store == nil || o.Store.db == nil || o.Triggers == nil || o.Progress == nil || o.Workspaces == nil || nilInterface(o.Budget) || o.Events == nil || o.DataDir == "" || o.Lifecycle == nil {
		return nil, fmt.Errorf("workflow service requires stores, workspaces, budget, event bus, data directory and lifecycle")
	}
	if o.API != nil && o.API.EventBus() != o.Events {
		return nil, fmt.Errorf("workflow API executor must share the actual event bus")
	}
	if o.Channels != nil {
		if e := o.Channels.validate(); e != nil {
			return nil, e
		}
		if !o.Channels.Integrations.UsesStore(o.Store.db) {
			return nil, fmt.Errorf("workflow channels must share the actual selected store")
		}
		host := *o.Channels
		o.Channels = &host
	}
	if o.Delivery != nil && (o.Channels == nil || !o.Delivery.UsesStore(o.Store.db) || !o.Delivery.UsesSecrets(o.Channels.Secrets) || !o.Delivery.UsesTransports(o.Channels.Transports)) {
		return nil, fmt.Errorf("workflow delivery must share the actual selected store, credentials and channel transports")
	}
	if o.Agents != nil {
		if e := o.Agents.validate(); e != nil {
			return nil, e
		}
		if o.Providers == nil {
			return nil, fmt.Errorf("workflow agent host requires actual default-provider resolver")
		}
		host := *o.Agents
		o.Agents = &host
	}
	if o.Context != nil {
		if e := o.Context.validate(); e != nil {
			return nil, e
		}
		host := *o.Context
		o.Context = &host
	}
	if o.Git != nil {
		if e := o.Git.validate(); e != nil {
			return nil, e
		}
		if o.Agents == nil || o.Providers == nil {
			return nil, fmt.Errorf("workflow Git host requires actual managed agent host and provider resolver")
		}
		o.Git = o.Git.clone()
		if nilInterface(o.GitHost) {
			o.GitHost = o.Git.asGitExecutionHost()
		}
	} else if !nilInterface(o.GitHost) {
		if e := o.GitHost.Validate(); e != nil {
			return nil, e
		}
		if o.Agents == nil || o.Providers == nil {
			return nil, fmt.Errorf("workflow Git host requires actual managed agent host and provider resolver")
		}
	}
	if o.Reviews != nil {
		if e := o.Reviews.validate(o.Store.db, o.Events, o.Budget); e != nil {
			return nil, e
		}
		host := *o.Reviews
		if host.Git != nil {
			host.Git = host.Git.clone()
		}
		o.Reviews = &host
	}
	if o.Proof != nil && (!o.Proof.UsesEvents(o.Events) || !o.Proof.UsesStore(o.Store.db)) {
		return nil, fmt.Errorf("workflow proof must share the actual selected store and event bus")
	}
	if o.Product != nil {
		if e := o.Product.validate(o.Store.db); e != nil {
			return nil, e
		}
		if o.Agents == nil {
			return nil, fmt.Errorf("workflow product requires actual managed agent host")
		}
		host := *o.Product
		o.Product = &host
	}
	if o.Swarm != nil && !o.Swarm.UsesStore(o.Store.db) {
		return nil, fmt.Errorf("workflow swarm task queue must share the actual selected store")
	}
	if o.Improve != nil && (!o.Improve.UsesStore(o.Store.db) || !o.Improve.UsesEvents(o.Events)) {
		return nil, fmt.Errorf("workflow improvement engine must share the actual store and event bus")
	}
	if o.Triggers.db != o.Store.db || o.Progress.db != o.Store.db {
		return nil, fmt.Errorf("workflow stores must share the same database")
	}
	if o.MaxParallelRuns < 1 {
		o.MaxParallelRuns = 2
	}
	if o.HTTPGuard != nil {
		guard := *o.HTTPGuard
		o.HTTPGuard = &guard
	}
	if nilInterface(o.Clock) {
		o.Clock = realClock{}
	}
	ctx, cancel := context.WithCancel(o.Lifecycle)
	s := &Service{o: o, ctx: ctx, stop: cancel, owned: map[string]bool{}, active: map[string]context.CancelFunc{}, skips: map[string]string{}, wake: make(chan struct{}, 1)}
	s.permits = map[string]bool{}
	s.parked = map[string]bool{}
	s.waiters = map[string]*permitWaiter{}
	s.budgets = map[string]*activeBudget{}
	s.approvalWaiters = map[string]approvalWake{}
	s.startDecisionWatcher()
	notices, unsubscribe := subscribeCancels(o.Store.db)
	s.workers.Go(func() { s.watchCancels(notices, unsubscribe) })
	for range 1 {
		s.workers.Go(s.worker)
	}
	return s, nil
}
func (s *Service) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}
func (s *Service) beginAdmission(ctx context.Context) (context.Context, func(), error) {
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil {
		s.mu.Unlock()
		return nil, nil, conflict("workflow service is shutting down")
	}
	s.admissions.Add(1)
	s.admitting++
	s.mu.Unlock()
	owned, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.ctx, cancel)
	return owned, func() {
		stop()
		cancel()
		s.mu.Lock()
		s.admitting--
		s.mu.Unlock()
		s.admissions.Done()
	}, nil
}
func (s *Service) Start(ctx context.Context, req StartRequest) (run WorkflowRun, e error) {
	ctx, done, e := s.beginAdmission(ctx)
	if e != nil {
		return run, e
	}
	defer done()
	if e = ctx.Err(); e != nil {
		return
	}
	if req.ValidatedVersion == nil {
		wf, err := s.o.Store.Get(ctx, req.WorkflowID)
		if err != nil {
			return run, err
		}
		if wf.WorkspaceID != req.WorkspaceID {
			return run, core.Error{Kind: core.NotFound, Detail: "workflow " + req.WorkflowID}
		}
		if _, e = s.o.Workspaces.Get(ctx, req.WorkspaceID); e != nil {
			return run, e
		}
	}
	scope, e := wire(req.Scope)
	if e != nil {
		return run, e
	}
	e = s.o.Store.db.WithWrite(ctx, func(tx *sql.Tx) error {
		if req.ValidatedVersion != nil {
			// Keep the check and insert under the same immediate write transaction.
			var current bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM workflows WHERE id=? AND workspace_id=? AND version=?)`,
				req.WorkflowID, req.WorkspaceID, *req.ValidatedVersion).Scan(&current); err != nil {
				return err
			}
			if !current {
				return RunVersionConflict()
			}
		}
		if req.IfIdle {
			var busy bool
			if e := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM workflow_runs WHERE workflow_id=? AND status IN ('pending','running'))", req.WorkflowID).Scan(&busy); e != nil {
				return e
			}
			if busy {
				return conflict("workflow already has an active run")
			}
		}
		var e error
		run, e = insertRunVersion(ctx, tx, req.WorkflowID, req.WorkspaceID, req.Input, req.CreatedBy, req.ValidatedVersion)
		if e != nil {
			return e
		}
		if req.Scope.StartNode != nil || req.Scope.ContinueUnfinished {
			_, e = tx.ExecContext(ctx, "UPDATE workflow_runs SET resume_scope_json=? WHERE id=?", scope, run.ID)
		}
		return e
	})
	if e != nil {
		return run, e
	}
	s.enqueueCommittedRun(run.ID, req.Observation)
	return run, nil
}

func (s *Service) enqueueCommittedRun(id string, observation *telemetry.DeferredSpan) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed && s.ctx.Err() == nil && !s.owned[id] {
		s.owned[id] = true
		if observation != nil {
			if s.observations == nil {
				s.observations = make(map[string]*telemetry.DeferredSpan)
			}
			s.observations[id] = observation
		}
		s.queue = append(s.queue, id)
		s.signal()
	}
}

func (s *Service) Close() {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.stop()
		s.mu.Unlock()
		s.admissions.Wait()
		s.workers.Wait()
		s.drivers.Wait()
		s.mu.Lock()
		s.queue = nil
		s.observations = nil
		s.owned = map[string]bool{}
		s.permits = map[string]bool{}
		s.parked = map[string]bool{}
		s.waiters = map[string]*permitWaiter{}
		s.budgets = map[string]*activeBudget{}
		s.approvalWaiters = map[string]approvalWake{}
		s.activeCount = 0
		s.skips = map[string]string{}
		s.mu.Unlock()
	})
}
func (s *Service) Cancel(ctx context.Context, id string) (*int64, error) {
	ctx, done, e := s.beginAdmission(ctx)
	if e != nil {
		return nil, e
	}
	defer done()
	rev, e := s.o.Store.RequestCancel(ctx, id)
	if e != nil || rev == nil {
		return rev, e
	}
	s.noticeCanceled(ctx, id)
	r, err := s.o.Store.GetRun(ctx, id)
	if err == nil {
		s.emit(r, nil)
	}
	return rev, nil
}

// CancelHeld stops an authorized settled run by clearing its saved hold.
func (s *Service) CancelHeld(ctx context.Context, run WorkflowRun) error {
	rev, err := s.o.Store.clearSettledRunHold(ctx, run)
	if err != nil || rev == nil {
		return err
	}
	run.Rev = *rev
	run.Hold, run.Overview = nil, nil
	s.emit(run, nil)
	return nil
}

func (s *Service) RetryNode(ctx context.Context, req RetryRequest) (WorkflowRun, error) {
	ctx, done, e := s.beginAdmission(ctx)
	if e != nil {
		return WorkflowRun{}, e
	}
	defer done()
	s.mu.Lock()
	owned := s.owned[req.RunID]
	s.mu.Unlock()
	if owned {
		return WorkflowRun{}, conflict("run is still active")
	}
	r, e := s.o.Store.GetRun(ctx, req.RunID)
	if e != nil {
		return r, e
	}
	wf, e := s.o.Store.DefinitionForRun(ctx, r)
	if e != nil {
		return r, e
	}
	found := false
	for _, n := range wf.Graph.Nodes {
		if n.ID == req.NodeID {
			found = true
		}
	}
	if !found {
		return r, invalid("unknown workflow node")
	}
	scope := RunScope{StartNode: &req.NodeID, OnlyNode: !req.IncludeDownstream}
	ids := []string{req.NodeID}
	var expectedRev *int64
	if req.IncludeDownstream {
		var planned bool
		ids = nil
		if req.Replay && s.o.RetryReplay != nil {
			expectedRev = &r.Rev
			ids, planned = s.o.RetryReplay(ctx, wf.Graph, req.NodeID)
		}
		if !planned {
			ids = nil
			for id := range DescendantsInclusive(wf.Graph, req.NodeID) {
				ids = append(ids, id)
			}
		}
	}
	if e = s.o.Store.prepareRetry(ctx, req.RunID, ids, req.Replay, scope, expectedRev); e != nil {
		return r, e
	}
	r, e = s.o.Store.GetRun(ctx, req.RunID)
	if e != nil {
		return r, e
	}
	s.mu.Lock()
	if !s.closed && s.ctx.Err() == nil {
		s.owned[r.ID] = true
		s.queue = append(s.queue, r.ID)
		s.signal()
	}
	s.mu.Unlock()
	return r, nil
}
func (s *Service) ResumeQueued(ctx context.Context) error {
	ctx, done, e := s.beginAdmission(ctx)
	if e != nil {
		return e
	}
	defer done()
	ids, e := s.o.Store.QueuedRunIDs(ctx)
	if e != nil {
		return e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.ctx.Err() != nil {
		return conflict("workflow service is shutting down")
	}
	for _, id := range ids {
		if !s.owned[id] {
			s.owned[id] = true
			s.queue = append(s.queue, id)
		}
	}
	s.signal()
	return nil
}
func (s *Service) RequestSkipCurrent(ctx context.Context, id string) (bool, error) {
	ctx, done, e := s.beginAdmission(ctx)
	if e != nil {
		return false, e
	}
	defer done()
	r, e := s.o.Store.GetRun(ctx, id)
	if e != nil {
		return false, e
	}
	if r.Status != RunRunning {
		return false, nil
	}
	if r.WaitingApproval {
		return false, invalid("an approval step must be approved or rejected")
	}
	for _, n := range r.Nodes {
		if n.Status == NodeRunning {
			s.mu.Lock()
			s.skips[id] = n.NodeID
			s.mu.Unlock()
			return true, nil
		}
	}
	return false, nil
}
func (s *Service) consumeSkip(id, node string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.skips[id] == node {
		delete(s.skips, id)
		return true
	}
	return false
}
func (s *Service) emit(r WorkflowRun, node *NodeRunState) {
	var id *string
	var summary *json.RawMessage
	if node != nil {
		id = &node.NodeID
		for i, n := range r.Nodes {
			if n.NodeID == node.NodeID {
				raw, nbytes, e := s.o.Store.MemoizedNodeSummary(r.ID, i, *node)
				if e == nil && nbytes <= 32*1024 {
					summary = &raw
				}
				break
			}
		}
	}
	done := uint32(0)
	for _, n := range r.Nodes {
		if n.Status == NodeSuccess || n.Status == NodeSkipped {
			done++
		}
	}
	var overview *json.RawMessage
	if r.Overview != nil {
		raw := encodeRaw(r.Overview)
		overview = &raw
	}
	_, _ = s.o.Events.Publish(events.WorkflowRunUpdated{WorkspaceID: r.WorkspaceID, RunID: r.ID, Status: string(r.Status), Overview: overview, NodeID: id, Rev: r.Rev, Node: summary, NodesDone: done, NodesTotal: uint32(len(r.Nodes)), WaitingApproval: r.WaitingApproval})
}
func (s *Service) publish(ctx context.Context, r *WorkflowRun, node *NodeRunState) error {
	rev, e := s.o.Store.UpdateRunProgress(ctx, r.ID, r.Nodes)
	if e != nil {
		return e
	}
	r.Rev = rev
	status, waiting, e := s.o.Store.RunStatus(ctx, r.ID)
	if e == nil && status != nil {
		r.Status = *status
		r.WaitingApproval = waiting
	}
	s.emit(*r, node)
	return e
}
func (s *Service) stopped(ctx context.Context, id string) bool {
	return ctx.Err() != nil || s.o.Store.IsCanceled(ctx, id)
}
func (s *Service) finish(ctx context.Context, r *WorkflowRun, files *RunContextFiles, canceled, timedOut bool) error {
	status := RunSuccess
	var msg *string
	expected := []RunStatus{RunPending, RunRunning}
	if canceled {
		held, e := s.settlePaused(ctx, *r)
		if held {
			return e
		}
		status = RunCanceled
		v := "canceled"
		msg = &v
		expected = []RunStatus{RunCanceled}
		for i := range r.Nodes {
			if r.Nodes[i].Status == NodePending || r.Nodes[i].Status == NodeRunning {
				r.Nodes[i].Status = NodeSkipped
			}
		}
	} else if timedOut {
		status = RunError
		v := "run exceeded the 10-hour time limit"
		msg = &v
	} else {
		for _, n := range r.Nodes {
			if n.Status == NodeError {
				status = RunError
				v := "one or more nodes failed"
				msg = &v
				break
			}
		}
	}

	// Source cancellation/timeout stops every retained child before draining chat.
	if (canceled || timedOut) && s.o.Agents != nil {
		for _, node := range r.Nodes {
			for _, sid := range node.Sessions {
				_ = s.o.Agents.Manager.KillSession(context.WithoutCancel(ctx), sid)
			}
		}
	}
	s.mu.Lock()
	active := s.budgets[r.ID]
	s.mu.Unlock()
	if active != nil {
		active.mu.Lock()
		progress := active.progress
		active.mu.Unlock()
		progress.Close()
	}
	rev, e := s.o.Store.UpdateRunIf(ctx, r.ID, expected, status, r.Nodes, msg, true)
	if e == nil && rev != nil {
		r.observeTerminal(status)
	}
	if e != nil && !canceled {
		return e
	}
	if e != nil {
		zero := int64(0)
		rev = &zero
	}
	if rev == nil {
		if !canceled && s.o.Store.IsCanceled(ctx, r.ID) {
			return s.finish(ctx, r, files, true, false)
		}
		return nil
	}
	r.Rev = *rev
	r.Status = status
	r.WaitingApproval = false

	wf, wfError := s.o.Store.DefinitionForRun(ctx, *r)
	var final []byte
	if status == RunSuccess {
		final = files.WriteFinalOutput()
	}
	if wfError == nil {
		var pack *string
		if !canceled && !timedOut {
			pack = s.assembleWorkflowProof(ctx, wf, r.ID, r.Nodes)
			if pack != nil {
				_ = s.o.Store.SetRunProofPack(ctx, r.ID, *pack)
				r.ProofPackID = copyPtr(pack)
			}
		}
		s.deliverWorkflowResult(ctx, wf, r.Nodes, status, pack, s.runInput(r.ID, wf, *r), final)
	}
	s.emit(*r, nil)
	return nil
}
func (s *Service) run(ctx context.Context, id string, observation *telemetry.DeferredSpan) {
	defer s.reapGitRun(s.ctx, id)
	r, e := s.o.Store.GetRun(ctx, id)
	if e != nil || r.Status != RunPending {
		return
	}
	r.finishObservation = observation.Start()
	wf, e := s.o.Store.DefinitionForRun(ctx, r)
	if e != nil {
		s.failAdmission(ctx, &r, e)
		return
	}
	if e = EnsureValid(wf.Graph); e != nil {
		s.failAdmission(ctx, &r, e)
		return
	}
	scope, e := s.o.Store.RunScope(ctx, id)
	if e != nil {
		s.failAdmission(ctx, &r, e)
		return
	}
	var order []string
	var selected bool
	if s.o.GraphOrder != nil && ctx.Err() == nil {
		order, selected = s.o.GraphOrder(ctx, wf.Graph)
	}
	if !selected {
		order, _ = TopologicalOrder(wf.Graph)
	}
	s.drive(ctx, &r, wf, scope, order)
}
func (s *Service) failAdmission(ctx context.Context, r *WorkflowRun, cause error) {
	msg := cause.Error()
	rev, e := s.o.Store.UpdateRunIf(ctx, r.ID, []RunStatus{RunPending, RunRunning}, RunError, []NodeRunState{}, &msg, true)
	if e == nil && rev != nil {
		r.observeTerminal(RunError)
		r.Status = RunError
		r.Rev = *rev
		r.Nodes = []NodeRunState{}
		s.emit(*r, nil)
	}
}

// observeTerminal is called only after the existing terminal write wins.
func (r *WorkflowRun) observeTerminal(status RunStatus) {
	if r.finishObservation == nil {
		return
	}
	switch status {
	case RunSuccess:
		r.finishObservation("ok")
	case RunError:
		r.finishObservation("error")
	case RunCanceled:
		r.finishObservation("cancelled")
	}
}

func (s *Service) gitHost() GitExecutionHost {
	if s == nil {
		return nil
	}
	if !nilInterface(s.o.GitHost) {
		return s.o.GitHost
	}
	return s.o.Git.asGitExecutionHost()
}
