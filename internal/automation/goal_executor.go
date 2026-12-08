package automation

import (
	"context"
	"fmt"
	"otto/internal/agentrun"
	"otto/internal/orderedjson"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"strings"
	"sync"
	"time"
)

type goalExecutorLease struct {
	mu      sync.Mutex
	closed  bool
	id      *string
	manager *sessionmanager.Manager
}

func (l *goalExecutorLease) adopt(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return false
	}
	l.id = &id
	return true
}
func (l *goalExecutorLease) session() *string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.id == nil {
		return nil
	}
	id := *l.id
	return &id
}
func (l *goalExecutorLease) stop() {
	l.mu.Lock()
	l.closed = true
	id := l.id
	l.mu.Unlock()
	if id == nil {
		return
	}
	// The enclosing budget limits observation. Actual exact-session retirement
	// remains owned/joined even if Go startup or lifecycle locking outlasts it.
	if e := l.manager.KillSession(context.Background(), *id); e == nil {
		l.mu.Lock()
		if l.id != nil && *l.id == *id {
			l.id = nil
		}
		l.mu.Unlock()
	}
}
func (s *GoalService) persistAgent(ctx context.Context, iteration string, index uint, executor GoalLoopAgentCfg, status, note string, sid, summary *string) {
	s.log("", "persist executor", s.repo().SetIterAgentAt(ctx, iteration, index, LoopAgentState{Name: executor.Name, Provider: executor.Provider, Model: executor.Model, Status: status, Note: note, SessionID: sid, OutputSummary: summary}))
}
func executorErrorNote(reason agentrun.FailReason) string {
	switch reason {
	case agentrun.Stuck:
		return "stuck — no output for ~3m"
	case agentrun.Timeout:
		return "timed out (per-phase grace elapsed)"
	case agentrun.Exited:
		return "session exited before writing its result"
	case agentrun.SessionGone:
		return "session is no longer live"
	case agentrun.CreateFailed:
		return "could not start"
	case agentrun.Stopped:
		return "stopped"
	case agentrun.Superseded:
		return "skipped — superseded"
	default:
		return "unknown error"
	}
}
func (s *GoalService) runExecutor(ctx context.Context, loop GoalLoop, iteration string, index uint32, agentIndex uint, executor GoalLoopAgentCfg, cwd, prompt string, h *GoalControl) string {
	own, cancel := context.WithCancel(ctx)
	if h.Interrupted.Load() {
		cancel()
	}
	waiter := make(chan struct{})
	go func() {
		defer close(waiter)
		if s.registry().UntilFlag(own, h.Interrupted.Load) == nil {
			cancel()
		}
	}()
	defer func() { cancel(); <-waiter }()
	output := goalExecutorOutPath(s.o.Roles.o.TempDir, loop.ID, index, agentIndex)
	outcome := s.o.Roles.o.Runs.RunWithRecovery(own, max(loop.Limits.MaxAttemptsPerExecutor, uint32(1)), []time.Duration{3 * time.Second}, nil, func(attempt context.Context, _ uint32) agentrun.RunOutcome {
		return s.executorAttempt(attempt, loop, iteration, index, agentIndex, executor, cwd, prompt, output, h)
	})
	if outcome.Raw != nil {
		summary := "(completed; no summary)"
		if parsed := ParseExecutorResult(*outcome.Raw); parsed != nil && parsed.Summary != "" {
			summary = parsed.Summary
		}
		s.persistAgent(context.WithoutCancel(ctx), iteration, agentIndex, executor, "done", summary, outcome.SessionID, &summary)
		return summary
	}
	note := executorErrorNote(outcome.Reason)
	s.persistAgent(context.WithoutCancel(ctx), iteration, agentIndex, executor, "error", note, outcome.SessionID, nil)
	return "(error: " + note + ")"
}
func (s *GoalService) executorAttempt(ctx context.Context, loop GoalLoop, iteration string, index uint32, agentIndex uint, executor GoalLoopAgentCfg, cwd, prompt, output string, h *GoalControl) agentrun.RunOutcome {
	if ctx.Err() != nil || h.Interrupted.Load() {
		return agentrun.RunOutcome{Reason: agentrun.Stopped}
	}
	own, cancel := context.WithTimeout(ctx, goalPhaseBudget(loop))
	defer cancel()
	lease := &goalExecutorLease{manager: s.o.Roles.o.Manager}
	defer lease.stop()
	done := make(chan goalExecutorFinished, 1)
	releaseWorker := reserveGoalWorker(&s.workers, h)
	go func() {
		defer releaseWorker()
		result := goalExecutorFinished{panicked: true}
		creating := true
		defer func() {
			if result.panicked {
				result.payload = recover()
				if creating {
					result.panicked = false
					result.out = agentrun.RunOutcome{Reason: agentrun.CreateFailed}
				}
			}
			done <- result
		}()
		provider := strings.TrimSpace(executor.Provider)
		if provider == "" {
			var e error
			provider, e = s.o.Roles.o.Providers.ResolveForWorkspace(own, loop.WorkspaceID, nil)
			if e != nil {
				s.log(loop.ID, "executor provider fallback", e)
				provider = "claude"
			}
		}
		metadata := orderedjson.New()
		metadata.Set("source", "goal_loop")
		metadata.Set("loop_id", loop.ID)
		metadata.Set("iter_idx", index)
		metadata.Set("agent_index", agentIndex)
		if model := strings.TrimSpace(executor.Model); model != "" {
			metadata.Set("model", model)
		}
		raw, e := orderedjson.Marshal(metadata)
		if e != nil {
			result.out.Reason = agentrun.CreateFailed
			result.panicked = false
			return
		}
		workspace, e := s.o.Roles.o.Workspaces.Get(own, loop.WorkspaceID)
		if e != nil {
			result.out.Reason = agentrun.CreateFailed
			result.panicked = false
			return
		}
		title := fmt.Sprintf("Loop: %s (iter %d)", executor.Name, index)
		row, e := s.o.Roles.o.Manager.Create(context.WithoutCancel(own), workspace, loop.CreatedBy, sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, Title: &title, CWD: &cwd, Meta: raw}, nil)
		creating = false
		if e != nil {
			result.out.Reason = agentrun.CreateFailed
			result.panicked = false
			return
		}
		if !lease.adopt(row.ID) {
			_ = s.o.Roles.o.Manager.KillSession(context.Background(), row.ID)
			result.out.Reason = agentrun.CreateFailed
			result.panicked = false
			return
		}
		result.out.SessionID = &row.ID
		s.persistAgent(own, iteration, agentIndex, executor, "running", "", &row.ID, nil)
		if own.Err() != nil || h.Interrupted.Load() {
			result.out.Reason = agentrun.Stopped
			result.panicked = false
			return
		}
		s.o.Roles.o.Manager.SubmitPrompt(own, row.ID, prompt)
		if own.Err() != nil || h.Interrupted.Load() {
			result.out.Reason = agentrun.Stopped
			result.panicked = false
			return
		}
		seconds := loop.Limits.PerPhaseTimeoutSecs
		result.out = s.o.Roles.o.Runs.WatchForResult(own, agentrun.WatchRequest{SessionID: row.ID, Provider: provider, ProviderSessionID: row.ProviderSessionID, CWD: cwd, OutPath: output, TimeoutSeconds: &seconds, WaitingIdle: 45 * time.Second, StuckIdle: 180 * time.Second, Guard: agentrun.WatchGuard{ResultOK: validGoalExecutorResult}, OnStatus: func(status agentrun.WatchStatus) {
			phase, note, state := PhaseExecuting, "", "running"
			if status == agentrun.WatchWaiting {
				phase, note, state = PhaseWaiting, "looks blocked on input — Open it to respond", "waiting"
			}
			s.persistAgent(own, iteration, agentIndex, executor, state, note, &row.ID, nil)
			s.log(loop.ID, "executor waiting phase", s.repo().SetPhase(own, loop.ID, phase))
			s.emit(loop, GoalRunning, phase, index, loop.ProgressPct)
		}})
		result.panicked = false
	}()
	result := goalSelectExecutorResult(ctx, own, h, done)
	if result.panicked {
		panic(result.payload)
	}
	if result.out.SessionID == nil {
		result.out.SessionID = lease.session()
	}
	return result.out
}
