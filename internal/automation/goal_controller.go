package automation

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/orderedjson"
	"strings"
	"time"
)

func (s *GoalService) controller(id string, h *GoalControl) {
	defer s.finishGoalWorker(h)
	defer func() {
		s.registry().deregister(id, h)
		s.mu.Lock()
		if s.owned[id] == h {
			delete(s.owned, id)
		}
		s.mu.Unlock()
	}()
	loop, e := s.repo().Get(s.ctx, id)
	if e != nil {
		s.log(id, "load controller budget", e)
		return
	}
	result := withinGoalBudget(s.ctx, &s.workers, s.registry(), h, remainingGoalRuntime(loop, chronotime.Now()), goalCleanupGrace, func(ctx context.Context) { s.controllerInner(ctx, id, h) })
	if result.Panicked {
		slog.Error("goal loop controller panicked", "loop_id", id, "panic", result.Panic)
		return
	}
	if result.Expired && s.registry().isCurrent(id, h) {
		ctx := context.Background()
		if h.Cancel.Load() {
			s.log(id, "settle Stop", s.finalize(ctx, id, GoalStopped, goalString("stopped by user"), nil))
		} else if !h.Paused.Load() {
			s.log(id, "settle deadline", s.finalize(ctx, id, GoalExhausted, goalString("time cap reached"), nil))
		}
	}
}
func goalPhaseBudget(loop GoalLoop) time.Duration {
	return time.Duration(min(loop.Limits.PerPhaseTimeoutSecs, uint64(goalHardCap/time.Second))) * time.Second
}
func (s *GoalService) controllerInner(ctx context.Context, id string, h *GoalControl) {
	started := time.Now()
	var prior *GoalLoopEvaluation
	if detail, e := s.repo().GetDetail(ctx, id); e == nil && len(detail.Iterations) > 0 {
		prior = detail.Iterations[len(detail.Iterations)-1].Evaluation
	}
	for {
		if s.ctx.Err() != nil {
			return
		}
		if h.Cancel.Load() {
			if s.registry().isCurrent(id, h) {
				s.log(id, "settle Stop", s.finalize(context.WithoutCancel(ctx), id, GoalStopped, goalString("stopped by user"), nil))
			}
			return
		}
		if h.Paused.Load() {
			if row, e := s.repo().Get(context.WithoutCancel(ctx), id); e == nil {
				s.cleanupSessions(context.WithoutCancel(ctx), row.WorkspaceID, id)
			}
			s.releaseHonoringStop(context.WithoutCancel(ctx), id, h)
			return
		}
		if h.Interrupted.Load() || ctx.Err() != nil {
			return
		}
		if time.Since(started) >= goalHardCap {
			s.log(id, "settle lifetime cap", s.finalize(ctx, id, GoalExhausted, goalString("controller lifetime cap reached"), nil))
			return
		}
		loop, e := s.repo().Get(ctx, id)
		if e != nil {
			s.log(id, "load loop", e)
			return
		}
		verificationOnly := goalEvaluationOnly(loop, prior)
		if !verificationOnly && loop.IterationsStarted >= loop.Limits.MaxIterations {
			s.log(id, "settle iteration cap", s.finalize(ctx, id, GoalExhausted, goalString("iteration cap reached"), nil))
			return
		}
		if loop.ElapsedSecsAt(chronotime.Now()) >= loop.Limits.MaxRuntimeSecs {
			s.log(id, "settle time cap", s.finalize(ctx, id, GoalExhausted, goalString("time cap reached"), nil))
			return
		}
		if loop.Limits.MaxCostUSD != nil {
			s.log(id, "block cost limit", s.block(ctx, id, "Per-loop cost accounting is unavailable. Remove the cost limit and use iteration/runtime limits to resume."))
			s.releaseHonoringStop(context.WithoutCancel(ctx), id, h)
			return
		}
		contextIn := loop.ContextDigest
		var iteration GoalLoopIteration
		if verificationOnly {
			iteration, e = s.repo().GetIteration(ctx, id, loop.CurrentIteration)
		} else {
			loop.Ledger.Verifications = []GoalHumanVerification{}
			loop.Ledger.ReviewPassed = false
			loop.Ledger.ResumeEvaluationIteration = nil
			s.log(id, "clear prior approvals", s.repo().SetLedger(ctx, id, loop.Ledger))
			var index uint32
			index, e = s.repo().BumpIterationsStarted(ctx, id)
			if e == nil {
				iteration, e = s.repo().AddIteration(ctx, id, loop.WorkspaceID, index, contextIn, loop.Config.Executors)
			}
		}
		if e != nil {
			s.log(id, "settle iteration creation", s.finalize(context.WithoutCancel(ctx), id, GoalFailed, nil, goalString(e.Error())))
			return
		}
		index := iteration.Idx
		cwd := loop.RepoPath
		if loop.WorktreePath != nil {
			cwd = *loop.WorktreePath
		}
		s.phase(ctx, loop, PhasePlanning, index)
		plan := iteration.Plan
		if !verificationOnly {
			plan, e = s.o.Roles.Run(ctx, loop, iteration.ID, "Planner", loop.Config.Planner, goalPlannerPrompt(loop, contextIn, prior, index), cwd, goalPhaseBudget(loop))
			if e != nil {
				s.log(id, "planner turn", e)
				plan = "(planner unavailable — executors should work directly toward the acceptance criteria)"
			}
		}
		s.log(id, "set iteration plan", s.repo().SetIterPlan(ctx, iteration.ID, plan))
		if h.stopped() {
			continue
		}
		s.phase(ctx, loop, PhaseExecuting, index)
		s.log(id, "set executing status", s.repo().UpdateIterationStatus(ctx, iteration.ID, "executing", false))
		summaries := []string{}
		if verificationOnly {
			for _, agent := range iteration.Agents {
				if agent.OutputSummary != nil {
					summaries = append(summaries, *agent.OutputSummary)
				}
			}
		}
		for i, executor := range loop.Config.Executors {
			if verificationOnly || h.stopped() {
				break
			}
			output := goalExecutorOutPath(s.o.Roles.o.TempDir, id, index, uint(i))
			_ = os.Remove(output)
			prompt := goalExecutorPrompt(loop, executor, plan, contextIn, output)
			_ = writeGoalOwnedFile(goalPromptPath(s.o.Roles.o.TempDir, id, index, uint(i)), []byte(prompt))
			summary := s.runExecutor(ctx, loop, iteration.ID, index, uint(i), executor, cwd, prompt, h)
			summaries = append(summaries, executor.Name+": "+summary)
		}
		if h.stopped() {
			continue
		}
		s.phase(ctx, loop, PhaseEvaluating, index)
		s.log(id, "set evaluating status", s.repo().UpdateIterationStatus(ctx, iteration.ID, "evaluating", false))
		evaluation, captures := s.evaluate(ctx, loop, iteration.ID, cwd, summaries, h)
		if h.stopped() {
			continue
		}
		ledger := loop.Ledger
		stagnant := RecordProgress(&ledger, evaluation)
		if stagnant && evaluation.Verdict != "blocked" {
			evaluation.Verdict = "blocked"
			evaluation.Feedback = "Two iterations produced the same unmet criteria and evidence. Choose a new approach before resuming."
		}
		if evaluation.Verdict == "blocked" && !strings.HasPrefix(evaluation.Feedback, "Work is ready for human") {
			ledger.Questions = append(ledger.Questions, GoalQuestion{ID: core.NewID(), Question: evaluation.Feedback})
		}
		ledger.NextAction = evaluation.Feedback
		s.log(id, "set ledger", s.repo().SetLedger(ctx, id, ledger))
		s.log(id, "set evaluation", s.repo().SetIterEvaluation(ctx, iteration.ID, evaluation))
		progress := min(evaluation.ProgressPct, uint32(100))
		applied, e := s.repo().UpdateRunningRuntime(ctx, id, PhaseEvaluating, index, progress)
		s.log(id, "set evaluation progress", e)
		if applied {
			s.emit(loop, GoalRunning, PhaseEvaluating, index, progress)
		}
		s.phase(ctx, loop, PhaseDigesting, index)
		s.log(id, "set digesting status", s.repo().UpdateIterationStatus(ctx, iteration.ID, "digesting", false))
		// The source passes the fixed digester prompt, not config.digester.prompt.
		digest, e := s.o.Roles.Run(ctx, loop, iteration.ID, "Digester", loop.Config.Digester, goalDigesterPrompt(contextIn, plan, summaries, evaluation), cwd, goalPhaseBudget(loop))
		if e != nil {
			digest = contextIn
		}
		s.log(id, "set iteration context", s.repo().SetIterContextOut(ctx, iteration.ID, digest))
		s.log(id, "set context digest", s.repo().SetContextDigest(ctx, id, digest))
		s.log(id, "finish iteration", s.repo().UpdateIterationStatus(ctx, iteration.ID, "done", true))
		if h.stopped() {
			continue
		}
		prior = &evaluation
		allMet := len(evaluation.Criteria) > 0
		for _, criterion := range evaluation.Criteria {
			allMet = allMet && criterion.Met
		}
		if evaluation.Verdict == "achieved" && allMet {
			status := s.assembleProof(ctx, loop, evaluation, captures, cwd)
			if h.stopped() {
				continue
			}
			if MissingRequiredProof(s.o.RequireProof, status) {
				prior.Feedback += "\n\n[Otto proof] You reported the goal done but did not produce a passing, machine-checked verification (test) command. Add one to an acceptance criterion (verify_kind=command) or run your tests, then report done."
				_, _ = s.o.Events.Publish(events.Notice{Level: "warn", Title: "Goal loop: proof required", Body: "Reported done without passing test evidence — continuing to gather proof."})
				s.clearContinuation(ctx, id)
				continue
			}
			if h.stopped() {
				continue
			}
			note := ""
			if status != nil {
				switch *status {
				case "passed":
					note = " Proof: passed."
				case "partial":
					note = " Proof: partial (no machine-checked test)."
				}
			}
			if loop.Config.RequireReview {
				reviewText, reviewErr := s.o.Roles.Run(ctx, loop, iteration.ID, "Completion reviewer", loop.Config.Evaluator, goalContext(loop)+"\nIndependently review the final work against the goal. Report concrete unresolved defects. Return JSON {\"approved\":true|false,\"findings\":[string]}. Approve only when no material issue remains.", cwd, goalPhaseBudget(loop))
				ledger.ReviewPassed = false
				if reviewErr == nil {
					raw := ParseReview(reviewText)
					if value, e := orderedjson.Decode(raw); e == nil {
						if object, ok := value.(*orderedjson.Object); ok {
							approved, _ := object.Get("approved")
							findings, _ := object.Get("findings")
							array, ok := findings.([]any)
							ledger.ReviewPassed = approved == true && ok && len(array) == 0
						}
					}
				} else {
					reviewText = reviewErr.Error()
				}
				ledger.ReviewSummary = reviewText
				s.log(id, "set completion review", s.repo().SetLedger(ctx, id, ledger))
				if h.stopped() {
					continue
				}
				if !ledger.ReviewPassed {
					s.clearContinuation(ctx, id)
					s.log(id, "block completion review", s.block(ctx, id, "Completion review has unresolved findings. Inspect the review evidence before resuming."))
					s.releaseHonoringStop(context.WithoutCancel(ctx), id, h)
					return
				}
			}
			summary := fmt.Sprintf("Goal achieved in %d iteration(s). %s%s", index, evaluation.Rationale, note)
			s.log(id, "settle achievement", s.finalize(ctx, id, GoalSucceeded, &summary, nil))
			return
		}
		s.clearContinuation(ctx, id)
		if evaluation.Verdict == "blocked" {
			summary := "Blocked — needs input. " + evaluation.Feedback
			if e := s.block(ctx, id, summary); e == nil {
				s.emit(loop, GoalBlocked, PhaseDone, index, progress)
			} else {
				s.log(id, "block evaluation", e)
			}
			_, _ = s.o.Events.Publish(events.Notice{Level: "warn", Title: "Goal loop blocked — needs input", Body: summary})
			s.releaseHonoringStop(context.WithoutCancel(ctx), id, h)
			return
		}
	}
}
func (s *GoalService) clearContinuation(ctx context.Context, id string) {
	s.log(id, "clear evaluation continuation", s.repo().EditLedger(ctx, id, func(ledger *GoalLoopLedger) error { ledger.ResumeEvaluationIteration = nil; return nil }))
}
