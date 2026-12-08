package automation

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"otto/internal/agentrun"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/orchestrator"
	"otto/internal/proof"
	"otto/internal/providerresolve"
	"otto/internal/reportdelivery"
	"otto/internal/sessionmanager"
	"otto/internal/skillinline"
	"otto/internal/workflows"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type ScheduledOptions struct {
	Tasks      *ScheduledTasksRepo
	Manager    *sessionmanager.Manager
	Runs       *agentrun.Service
	Providers  *providerresolve.Resolver
	Workspaces *workspaces.Repo
	Trust      *sessionmanager.TrustStore
	Events     *events.Bus
	Notices    *RunNotices
	Proof      *proof.Service
	Delivery   *reportdelivery.Service
	DataDir    string
	// Source optional runtime capabilities are explicit borrowed real services.
	// Configured capabilities require their genuine composed hosts.
	Workflows          *workflows.Service
	Orchestrator       *orchestrator.Orchestrator
	Skills             *skillinline.Resolver
	MaxConcurrent      int
	CadenceTickPlanner CadenceTickPlannerFunc
}
type scheduledControl struct {
	cancel context.CancelFunc
	ctx    context.Context
	// Protected by ScheduledService.mu; only the user's CancelRun sets this.
	userStopped bool
	mu          sync.Mutex
	live        *string
}
type ScheduledService struct {
	o                   ScheduledOptions
	ctx                 context.Context
	cancel              context.CancelFunc
	mu                  sync.Mutex
	closed              bool
	recovering          bool
	controls            map[string]*scheduledControl
	claims              map[string]bool
	admissions, workers sync.WaitGroup
	closeOnce           sync.Once
	closedDone          chan struct{}
	permits             chan struct{}
	// Test-only clock durations retain the source production defaults.
	settleHold time.Duration
	// Configure before admission; nil retains the original context-owned timer.
	settleWait func(context.Context, time.Duration) bool
}

func NewScheduledService(ctx context.Context, o ScheduledOptions) (*ScheduledService, error) {
	if ctx == nil || o.Tasks == nil || o.Manager == nil || o.Runs == nil || o.Providers == nil || o.Workspaces == nil || o.Trust == nil || o.Events == nil || o.Notices == nil || !filepath.IsAbs(o.DataDir) {
		return nil, internal("scheduled tasks require actual repositories, manager, runner, providers, trust, event bus and absolute data directory")
	}
	if o.Delivery != nil && !o.Delivery.UsesStore(o.Tasks.store) {
		return nil, internal("scheduled-task delivery must use the same selected state")
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if _, e := os.Lstat(filepath.Join(o.DataDir, "OTTO_MIGRATION_VALIDATION_ONLY")); e == nil {
		return nil, internal("validation-only profile requires explicit adoption before automation")
	} else if !errors.Is(e, os.ErrNotExist) {
		return nil, e
	}
	n := o.MaxConcurrent
	if n <= 0 {
		n = 2
	}
	life, cancel := context.WithCancel(ctx)
	return &ScheduledService{o: o, ctx: life, cancel: cancel, controls: map[string]*scheduledControl{}, claims: map[string]bool{}, closedDone: make(chan struct{}), permits: make(chan struct{}, n), settleHold: time.Minute}, nil
}
func (s *ScheduledService) Close() {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.cancel()
		for _, c := range s.controls {
			c.cancel()
		}
		s.mu.Unlock()
		go func() { s.admissions.Wait(); s.workers.Wait(); close(s.closedDone) }()
	})
	<-s.closedDone
}
func (s *ScheduledService) ActiveRuns() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.claims) }
func (s *ScheduledService) CancelRun(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.controls[id]; c != nil {
		c.userStopped = true
		c.cancel()
		return true
	}
	return false
}
func (s *ScheduledService) preflight(task ScheduledTask) error {
	if task.AttachProof && s.o.Proof == nil {
		return internal("scheduled-task proof packs are unavailable until the concrete proof service is composed")
	}
	if DestinationKind(task.Destination) != "none" && s.o.Delivery == nil {
		return internal("scheduled-task destination delivery is unavailable until the concrete destination service is composed")
	}
	if task.Skill != nil && *task.Skill != "" && s.o.Skills == nil {
		return internal("scheduled-task skill composition is unavailable")
	}
	if task.Kind == "workflow" && s.o.Workflows == nil {
		return internal("scheduled-task workflow execution requires the actual workflow service")
	}
	if task.Kind != "workflow" && strings.TrimSpace(task.Provider) != "shell" && (task.CreatedBy == nil || *task.CreatedBy == "") && s.o.Orchestrator == nil {
		return internal("ownerless scheduled tasks require the actual headless orchestrator")
	}
	return nil
}
func cloneTask(task ScheduledTask) (ScheduledTask, error) {
	raw, e := sourceJSON(task)
	if e != nil {
		return ScheduledTask{}, e
	}
	var cloned ScheduledTask
	e = json.Unmarshal(raw, &cloned)
	cloned.ScheduleGeneration = task.ScheduleGeneration
	cloned.AdmissionGeneration = task.AdmissionGeneration
	return cloned, e
}
func (s *ScheduledService) SpawnRun(ctx context.Context, task ScheduledTask, trigger string) (ScheduledTaskRun, error) {
	if e := ctx.Err(); e != nil {
		return ScheduledTaskRun{}, e
	}
	if e := s.preflight(task); e != nil {
		return ScheduledTaskRun{}, e
	}
	captured, e := cloneTask(task)
	if e != nil {
		return ScheduledTaskRun{}, e
	}
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil {
		s.mu.Unlock()
		return ScheduledTaskRun{}, internal("scheduled-task service is closed")
	}
	if s.recovering {
		s.mu.Unlock()
		return ScheduledTaskRun{}, core.Error{Kind: core.Conflict, Detail: "scheduled-task startup recovery is in progress"}
	}
	if s.claims[task.ID] {
		s.mu.Unlock()
		return ScheduledTaskRun{}, core.Error{Kind: core.Conflict, Detail: "a run of this task is already in progress"}
	}
	s.claims[task.ID] = true
	s.admissions.Add(1)
	s.mu.Unlock()
	defer s.admissions.Done()
	admittedCtx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.ctx, cancel)
	defer func() { stop(); cancel() }()
	run, e := s.o.Tasks.AdmitRun(admittedCtx, captured, trigger)
	if e != nil {
		s.mu.Lock()
		delete(s.claims, task.ID)
		s.mu.Unlock()
		return ScheduledTaskRun{}, e
	}
	runCtx, runCancel := context.WithCancel(s.ctx)
	control := &scheduledControl{ctx: runCtx, cancel: runCancel}
	s.mu.Lock()
	s.controls[run.ID] = control
	s.workers.Add(1)
	s.mu.Unlock()
	s.emit(captured, run.ID, "running")
	s.launch(captured, run, trigger, control, nil)
	return run, nil
}
func (s *ScheduledService) launch(captured ScheduledTask, run ScheduledTaskRun, trigger string, control *scheduledControl, workflowName *string) {
	go func() {
		defer s.workers.Done()
		defer control.cancel()
		defer func() {
			failure := recover()
			s.mu.Lock()
			delete(s.controls, run.ID)
			delete(s.claims, captured.ID)
			s.mu.Unlock()
			// A Rust spawned-task panic drops its in-flight guard and leaves the
			// durable running row for boot reap; it does not kill the daemon.
			if failure != nil {
				slog.Error("scheduled task worker panicked", "task_id", captured.ID, "run_id", run.ID, "panic", failure)
			}
		}()
		served := servedFor(captured)
		var result executionResult
		if workflowName != nil && run.WorkflowRunID != nil {
			result = s.waitWorkflow(control.ctx, *workflowName, *run.WorkflowRunID)
		} else {
			result = s.execute(control.ctx, captured, run.ID, control)
		}
		// The owning daemon's cancellation drops this waiter, not its durable
		// handoff or served occurrence. Only explicit Stop cancels the workflow
		// and settles it. Snapshot intent and retire normal execution admission
		// together so a later owner cancellation cannot turn finishing into Stop.
		s.mu.Lock()
		userStopped := control.userStopped
		interrupted := control.ctx.Err() != nil && !userStopped
		if !userStopped {
			delete(s.controls, run.ID)
		}
		s.mu.Unlock()
		if interrupted {
			return
		}
		if userStopped {
			result = s.stopResult(run.ID, control, result)
		}
		s.mu.Lock()
		delete(s.controls, run.ID)
		s.mu.Unlock()
		s.finishResult(captured, run.ID, trigger, served, result)
	}()
}

func (s *ScheduledService) emit(task ScheduledTask, id, status string) {
	_, _ = s.o.Events.Publish(events.ScheduledTaskRunUpdated{WorkspaceID: task.WorkspaceID, TaskID: task.ID, RunID: id, Status: status})
}
func (s *ScheduledService) remember(control *scheduledControl, sid string) {
	control.mu.Lock()
	control.live = &sid
	control.mu.Unlock()
}
func (s *ScheduledService) stopResult(id string, c *scheduledControl, result executionResult) executionResult {
	ctx := context.Background()
	row, e := s.o.Tasks.CancelHandoff(ctx, id)
	if e != nil {
		row, _ = s.o.Tasks.GetRun(ctx, id)
	}
	ids := []string{}
	if row.SessionID != nil && *row.SessionID != "" {
		ids = append(ids, *row.SessionID)
	}
	c.mu.Lock()
	if c.live != nil && *c.live != "" && (len(ids) == 0 || ids[0] != *c.live) {
		ids = append(ids, *c.live)
	}
	c.mu.Unlock()
	for _, sid := range ids {
		_ = s.o.Manager.KillSession(ctx, sid)
	}
	var sid *string
	if len(ids) > 0 {
		sid = &ids[len(ids)-1]
	}
	if sid == nil {
		sid = result.SessionID
	}
	return executionResult{Failure: internal("stopped from Otto before it finished"), Canceled: true, SessionID: sid, WorkflowRunID: row.WorkflowRunID, Attempts: max(result.Attempts, 1)}
}
func scheduledSleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
func (s *ScheduledService) log(message string, e error) {
	if e != nil {
		slog.Warn(message, "error", e)
	}
}
