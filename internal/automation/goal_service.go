package automation

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/orderedjson"
	"otto/internal/proof"
	"otto/internal/sessionsrepo"
	"path/filepath"
	"sync"
)

type GoalOptions struct {
	Roles   *GoalRoles
	Proof   *proof.Service
	Events  *events.Bus
	Notices *RunNotices
	DataDir string
	// Captured source opt-in policy; this never starts a controller by itself.
	RequireProof bool
}
type GoalService struct {
	o                   GoalOptions
	ctx                 context.Context
	cancel              context.CancelFunc
	mu                  sync.Mutex
	closed              bool
	recovering          bool
	owned               map[string]*GoalControl
	retiring            map[string]map[*goalGeneration]struct{}
	admissions, workers sync.WaitGroup
	once                sync.Once
	done                chan struct{}
}

func NewGoalService(ctx context.Context, o GoalOptions) (*GoalService, error) {
	if ctx == nil || o.Roles == nil || o.Roles.o.Goals == nil || o.Roles.o.Goals.store == nil || o.Roles.ctx == nil || o.Proof == nil || o.Proof.Repository() == nil || o.Events == nil || o.Notices == nil || !filepath.IsAbs(o.DataDir) {
		return nil, internal("goal loops require actual roles, proof, event bus, notices and selected absolute data directory")
	}
	if !o.Proof.UsesStore(o.Roles.o.Goals.store) || o.Notices.o.Store != o.Roles.o.Goals.store {
		return nil, internal("goal-loop dependencies must use the same selected state")
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if _, e := os.Lstat(filepath.Join(o.DataDir, "OTTO_MIGRATION_VALIDATION_ONLY")); e == nil {
		return nil, internal("validation-only profile requires explicit adoption before automation")
	} else if !errors.Is(e, os.ErrNotExist) {
		return nil, e
	}
	life, cancel := context.WithCancel(ctx)
	return &GoalService{o: o, ctx: life, cancel: cancel, owned: map[string]*GoalControl{}, retiring: map[string]map[*goalGeneration]struct{}{}, done: make(chan struct{})}, nil
}
func (s *GoalService) repo() *GoalLoopsRepo    { return s.o.Roles.o.Goals }
func (s *GoalService) registry() *GoalRegistry { return s.o.Roles.o.Registry }
func (s *GoalService) admit(ctx context.Context) (context.Context, func(), error) {
	if e := ctx.Err(); e != nil {
		return nil, nil, e
	}
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil {
		s.mu.Unlock()
		return nil, nil, internal("goal-loop service is closed")
	}
	if s.recovering {
		s.mu.Unlock()
		return nil, nil, core.Error{Kind: core.Conflict, Detail: "goal-loop startup recovery is in progress"}
	}
	s.admissions.Add(1)
	s.mu.Unlock()
	own, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.ctx, cancel)
	return own, func() { stop(); cancel(); s.admissions.Done() }, nil
}
func (s *GoalService) ActiveLoops() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.owned) }

// Close models daemon interruption, not the user's Stop action. Active rows
// remain recoverable; explicit boot recovery preserves their working files.
func (s *GoalService) Close() {
	s.once.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.cancel()
		for _, h := range s.owned {
			h.Interrupted.Store(true)
		}
		s.mu.Unlock()
		s.registry().Ring()
		s.admissions.Wait()
		s.workers.Wait()
		close(s.done)
	})
	<-s.done
}
func (s *GoalService) Start(ctx context.Context, id string) error {
	ctx, release, e := s.admit(ctx)
	if e != nil {
		return e
	}
	defer release()
	operation, e := s.registry().Operation(ctx, id)
	if e != nil {
		return e
	}
	defer operation()
	return s.startLocked(ctx, id)
}
func (s *GoalService) startLocked(ctx context.Context, id string) error {
	if e := s.registry().RequireIdle(id); e != nil {
		return e
	}
	loop, e := s.repo().Get(ctx, id)
	if e != nil {
		return e
	}
	if remainingGoalRuntime(loop, chronotime.Now()) == 0 {
		return core.Error{Kind: core.Conflict, Detail: "this loop has no runtime left"}
	}
	tree, e := ProvisionGoalWorktree(ctx, s.o.DataDir, loop)
	if e != nil {
		return e
	}
	fresh, e := s.repo().Get(ctx, id)
	if e != nil {
		return e
	}
	if !admitGoalStart(fresh.Status, remainingGoalRuntime(fresh, chronotime.Now())) {
		return nil
	}
	if e = s.repo().SetBranch(ctx, id, tree.Branch, tree.Path, tree.Base); e != nil {
		return e
	}
	applied, e := s.repo().MarkRunning(ctx, id, chronotime.Now())
	if e != nil || !applied {
		return e
	}
	fresh, e = s.repo().Get(ctx, id)
	if e != nil {
		return e
	}
	if !admitGoalStart(fresh.Status, remainingGoalRuntime(fresh, chronotime.Now())) || ctx.Err() != nil {
		return ctx.Err()
	}
	h := NewGoalControl()
	s.registry().replace(id, h)
	s.mu.Lock()
	s.owned[id] = h
	s.trackGoalLocked(id, h)
	s.workers.Add(1)
	s.mu.Unlock()
	s.emit(loop, GoalRunning, PhasePlanning, loop.CurrentIteration, loop.ProgressPct)
	go s.controller(id, h)
	return nil
}
func (s *GoalService) Pause(ctx context.Context, id string) error {
	ctx, release, e := s.admit(ctx)
	if e != nil {
		return e
	}
	defer release()
	operation, e := s.registry().Operation(ctx, id)
	if e != nil {
		return e
	}
	defer operation()
	return s.pauseLocked(ctx, id)
}
func (s *GoalService) pauseLocked(ctx context.Context, id string) error {
	applied, e := s.repo().PauseRunning(ctx, id)
	if e != nil || !applied {
		return e
	}
	loop, e := s.repo().Get(ctx, id)
	if e != nil {
		return e
	}
	if h := s.registry().current(id); h != nil {
		h.Paused.Store(true)
		h.Interrupted.Store(true)
		s.registry().Ring()
	}
	s.cleanupSessions(context.WithoutCancel(ctx), loop.WorkspaceID, id)
	s.emit(loop, GoalPaused, loop.Phase, loop.CurrentIteration, loop.ProgressPct)
	return nil
}
func (s *GoalService) Stop(ctx context.Context, id string) error {
	ctx, release, e := s.admit(ctx)
	if e != nil {
		return e
	}
	defer release()
	operation, e := s.registry().Operation(ctx, id)
	if e != nil {
		return e
	}
	defer operation()
	return s.stopLocked(ctx, id)
}
func (s *GoalService) stopLocked(ctx context.Context, id string) error {
	loop, e := s.repo().Get(ctx, id)
	if e != nil {
		return e
	}
	if loop.Status.IsTerminal() {
		return nil
	}
	current := s.registry().current(id)
	if current != nil {
		current.Cancel.Store(true)
		current.Interrupted.Store(true)
		s.registry().Ring()
	}
	s.cleanupSessions(context.WithoutCancel(ctx), loop.WorkspaceID, id)
	if current == nil {
		return s.finalize(context.WithoutCancel(ctx), id, GoalStopped, goalString("stopped by user"), nil)
	}
	return nil
}
func (s *GoalService) RecoverInterrupted(ctx context.Context) (int, error) {
	s.mu.Lock()
	if s.closed || s.recovering || len(s.owned) != 0 {
		s.mu.Unlock()
		return 0, core.Error{Kind: core.Conflict, Detail: "goal-loop recovery requires an idle service"}
	}
	s.recovering = true
	s.admissions.Add(1)
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.recovering = false; s.mu.Unlock(); s.admissions.Done() }()
	rows, e := s.repo().FailRunning(ctx, "Interrupted by a daemon restart — Resume to continue with preserved work.")
	if e != nil {
		return 0, e
	}
	for _, row := range rows {
		s.cleanupSessions(ctx, row.WorkspaceID, row.ID)
	}
	return len(rows), nil
}
func (s *GoalService) emit(loop GoalLoop, status GoalLoopStatus, phase GoalLoopPhase, index, progress uint32) {
	_, _ = s.o.Events.Publish(events.GoalLoopUpdated{WorkspaceID: loop.WorkspaceID, LoopID: loop.ID, Status: string(status), Phase: string(phase), CurrentIteration: index, ProgressPct: progress})
}
func (s *GoalService) log(id, what string, e error) {
	if e != nil {
		slog.Warn("goal-loop bookkeeping failed", "loop_id", id, "write", what, "error", e)
	}
}
func (s *GoalService) phase(ctx context.Context, loop GoalLoop, phase GoalLoopPhase, index uint32) {
	progress := loop.ProgressPct
	if fresh, e := s.repo().Get(ctx, loop.ID); e == nil {
		progress = fresh.ProgressPct
	}
	applied, e := s.repo().UpdateRunningRuntime(ctx, loop.ID, phase, index, progress)
	s.log(loop.ID, "update phase", e)
	if applied {
		s.emit(loop, GoalRunning, phase, index, progress)
	}
}
func (s *GoalService) cleanupSessions(ctx context.Context, workspace, id string) {
	cleanup, cancel := context.WithTimeout(ctx, goalCleanupGrace)
	defer cancel()
	sessions, e := s.o.Roles.o.Manager.ListFiltered(cleanup, []sessionsrepo.Scope{{WorkspaceID: workspace}}, sessionsrepo.ListFilter{Source: goalString("goal_loop")})
	if e != nil {
		return
	}
	for _, session := range sessions {
		value, e := orderedjson.Decode(session.Meta)
		if e != nil {
			continue
		}
		object, ok := value.(*orderedjson.Object)
		if !ok {
			continue
		}
		loopID, _ := object.Get("loop_id")
		if loopID == id {
			s.log(id, "executor cleanup", s.o.Roles.o.Manager.KillSession(cleanup, session.ID))
		}
	}
}
func (s *GoalService) finalize(ctx context.Context, id string, status GoalLoopStatus, summary, failure *string) error {
	loop, e := s.repo().Get(ctx, id)
	if e != nil {
		return e
	}
	written := SettleGoalStatus(ctx, s.repo(), s.o.Events, id, status, summary, failure)
	s.cleanupSessions(ctx, loop.WorkspaceID, id)
	stored := status
	if written != nil {
		stored = loop.Status
		if row, e := s.repo().Get(ctx, id); e == nil {
			stored = row.Status
		}
	}
	phase := loop.Phase
	if stored.IsTerminal() {
		phase = PhaseDone
	}
	s.emit(loop, stored, phase, loop.CurrentIteration, loop.ProgressPct)
	return written
}
func (s *GoalService) block(ctx context.Context, id, summary string) error {
	loop, e := s.repo().Get(ctx, id)
	if e != nil {
		return e
	}
	written := SettleGoalStatus(ctx, s.repo(), s.o.Events, id, GoalBlocked, &summary, nil)
	s.cleanupSessions(ctx, loop.WorkspaceID, id)
	if written != nil {
		stored := loop.Status
		if row, e := s.repo().Get(ctx, id); e == nil {
			stored = row.Status
		}
		s.emit(loop, stored, loop.Phase, loop.CurrentIteration, loop.ProgressPct)
	}
	return written
}
func (s *GoalService) releaseHonoringStop(ctx context.Context, id string, h *GoalControl) {
	operation, e := s.registry().Operation(ctx, id)
	if e != nil {
		return
	}
	defer operation()
	wasCurrent := s.registry().deregister(id, h)
	if goalStopLandedWhileRegistered(wasCurrent, h) {
		s.log(id, "settle Stop", s.finalize(ctx, id, GoalStopped, goalString("stopped by user"), nil))
	}
}

func goalString(value string) *string { return &value }
