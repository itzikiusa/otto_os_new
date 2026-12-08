package automation

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"otto/internal/chronotime"
	"otto/internal/core"
	"unicode/utf8"
)

// RetryExecutor owns one selected blocked-loop slot. Ledger invalidation and
// continuation are durable before launch, so a later Resume evaluates the new
// work instead of dispatching every executor again.
func (s *GoalService) RetryExecutor(ctx context.Context, id string, iteration uint32, agent uint) error {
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
	return s.retryLocked(ctx, id, iteration, agent)
}
func (s *GoalService) retryLocked(ctx context.Context, id string, iteration uint32, agent uint) error {
	loop, e := s.repo().Get(ctx, id)
	if e != nil {
		return e
	}
	if loop.Status != GoalBlocked {
		return core.Error{Kind: core.Invalid, Detail: "can only retry an executor while the loop is blocked"}
	}
	if remainingGoalRuntime(loop, chronotime.Now()) == 0 {
		return core.Error{Kind: core.Conflict, Detail: "this loop has no runtime left"}
	}
	iter, e := s.repo().GetIteration(ctx, id, iteration)
	if e != nil {
		return e
	}
	if uint64(agent) >= uint64(len(loop.Config.Executors)) {
		return core.Error{Kind: core.NotFound, Detail: "executor"}
	}
	executor := loop.Config.Executors[agent]
	if e = s.registry().RequireIdle(id); e != nil {
		return e
	}
	if iteration != loop.CurrentIteration {
		return core.Error{Kind: core.Invalid, Detail: "only the current iteration can be retried"}
	}
	prompt, e := os.ReadFile(goalPromptPath(s.o.Roles.o.TempDir, id, iteration, uint(agent)))
	if e != nil || !utf8.Valid(prompt) {
		return core.Error{Kind: core.NotFound, Detail: "executor prompt (nothing to retry)"}
	}
	if loop.WorktreePath == nil {
		return core.Error{Kind: core.Invalid, Detail: "loop has no worktree"}
	}
	ledger := loop.Ledger
	ledger.Verifications = []GoalHumanVerification{}
	ledger.ReviewPassed = false
	ledger.ResumeEvaluationIteration = &iteration
	if e = s.repo().SetLedger(ctx, id, ledger); e != nil {
		return e
	}
	if e = s.repo().SetIterEvaluation(ctx, iter.ID, fallbackGoalEvaluation("executor retried; fresh evaluation required")); e != nil {
		return e
	}
	if e = os.Remove(goalExecutorOutPath(s.o.Roles.o.TempDir, id, iteration, uint(agent))); e != nil && !errors.Is(e, os.ErrNotExist) {
		return internal(e.Error())
	}
	applied, e := s.repo().MarkRunning(ctx, id, chronotime.Now())
	if e != nil || !applied {
		return e
	}
	fresh, e := s.repo().Get(ctx, id)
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
	s.phase(ctx, loop, PhaseExecuting, iteration)
	go s.retryExecutor(loop, iter, agent, executor, string(prompt), h)
	return nil
}

func (s *GoalService) retryExecutor(loop GoalLoop, iter GoalLoopIteration, agent uint, executor GoalLoopAgentCfg, prompt string, h *GoalControl) {
	defer s.finishGoalWorker(h)
	defer func() {
		s.registry().deregister(loop.ID, h)
		s.mu.Lock()
		if s.owned[loop.ID] == h {
			delete(s.owned, loop.ID)
		}
		s.mu.Unlock()
	}()
	fresh, e := s.repo().Get(s.ctx, loop.ID)
	budget := remainingGoalRuntime(fresh, chronotime.Now())
	if e != nil {
		budget = 0
	}
	result := withinGoalBudget(s.ctx, &s.workers, s.registry(), h, budget, goalCleanupGrace, func(ctx context.Context) {
		s.runExecutor(ctx, loop, iter.ID, iter.Idx, uint(agent), executor, *loop.WorktreePath, prompt, h)
	})
	if result.Panicked {
		slog.Error("goal executor retry panicked", "loop_id", loop.ID, "panic", result.Panic)
		return
	}
	// Daemon interruption leaves persisted Running state for explicit recovery.
	if s.ctx.Err() != nil {
		return
	}
	ctx := context.Background()
	operation, e := s.registry().Operation(ctx, loop.ID)
	if e != nil {
		return
	}
	defer operation()
	if !s.registry().isCurrent(loop.ID, h) {
		return
	}
	switch {
	case h.Cancel.Load():
		s.log(loop.ID, "settle retry Stop", s.finalize(ctx, loop.ID, GoalStopped, goalString("stopped by user"), nil))
	case h.Paused.Load():
		s.cleanupSessions(ctx, loop.WorkspaceID, loop.ID)
	case result.Expired:
		s.log(loop.ID, "settle retry deadline", s.finalize(ctx, loop.ID, GoalExhausted, goalString("time cap reached"), nil))
	default:
		if e = s.block(ctx, loop.ID, "Executor retry finished. Resume for a fresh evaluation."); e == nil {
			s.emit(loop, GoalBlocked, PhaseDone, iter.Idx, loop.ProgressPct)
		} else {
			s.log(loop.ID, "block executor retry", e)
		}
	}
}
