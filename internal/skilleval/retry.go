package skilleval

import (
	"context"
	"fmt"
	"os"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/skillevalcore"
	"otto/internal/skillevalscore"
	"otto/internal/skillmodel"
	"sync/atomic"
)

func (r *Runtime) completeValidationRetry(ctx context.Context, id, itID string, index uint64, final skillmodel.EvalValidationState, previous *skillmodel.EvalScore, flag *atomic.Bool) error {
	call, stop := skillevalscore.CancellableContext(ctx, flag)
	var result error
	if flag != nil && flag.Load() {
		result = core.Error{Kind: core.Conflict, Detail: "evaluation cancelled"}
	} else {
		result = r.o.Evals.SetIterAgentAt(call, itID, index, final)
		if result == nil {
			result = r.o.Scoring.PublishValidationRetry(call, id, itID, previous)
		}
		if flag != nil && flag.Load() {
			result = core.Error{Kind: core.Conflict, Detail: "evaluation cancelled"}
		}
	}
	stop()
	status := skillmodel.EvalDone
	var reason *string
	if result != nil {
		status = skillmodel.EvalError
		s := result.Error()
		reason = &s
	}
	_, e := r.o.Evals.FinishRunning(ctx, id, status, reason)
	return e
}
func (r *Runtime) RetryValidation(parent context.Context, user identity.User, id, itID string, index uint64) (skillmodel.SkillEval, error) {
	ctx, done, e := r.admit(parent)
	if e != nil {
		return skillmodel.SkillEval{}, e
	}
	defer done()
	v, e := r.o.Evals.GetEval(ctx, id)
	if e != nil {
		return v, e
	}
	if e = r.o.Roles.Check(ctx, user, v.WorkspaceID, auth.Editor); e != nil {
		return v, e
	}
	guard, ok := r.registry.Claim(id + ":retry:validation")
	if !ok {
		return v, core.Error{Kind: core.Conflict, Detail: "this agent retry is already running"}
	}
	owned := false
	defer func() {
		if !owned {
			guard.Release()
		}
	}()
	refuse := func(v skillmodel.SkillEval) error {
		if v.Status == skillmodel.EvalRunning || v.Status == skillmodel.EvalCancelled {
			return core.Error{Kind: core.Conflict, Detail: "retry requires a finished, non-cancelled evaluation"}
		}
		return nil
	}
	if e = refuse(v); e != nil {
		return v, e
	}
	initial, e := findIteration(v, itID)
	if e != nil {
		return v, e
	}
	if index >= uint64(len(initial.Agents)) {
		return v, core.Error{Kind: core.NotFound, Detail: "validation"}
	}
	var diff *string
	if initial.WorktreePath != nil {
		// The private source-test seam may only pause or fail this existing
		// best-effort read; it cannot supply fabricated Git output.
		var prepErr error
		if r.beforeRetryDiff != nil {
			prepErr = r.beforeRetryDiff(ctx, *initial.WorktreePath)
		}
		if prepErr == nil {
			diff = r.validatorDiff(ctx, *initial.WorktreePath)
		}
	}
	unlock, e := skillevalscore.UpdateGuard(ctx, id)
	if e != nil {
		return v, e
	}
	locked := true
	defer func() {
		if locked {
			unlock()
		}
	}()
	v, e = r.o.Evals.GetEval(ctx, id)
	if e != nil {
		return v, e
	}
	if e = refuse(v); e != nil {
		return v, e
	}
	it, e := findIteration(v, itID)
	if e != nil {
		return v, e
	}
	if index >= uint64(len(it.Agents)) {
		return v, core.Error{Kind: core.NotFound, Detail: "validation"}
	}
	base := it.Agents[int(index)]
	if it.WorktreePath == nil {
		return v, core.Error{Kind: core.Invalid, Detail: "worktree no longer available — re-run the evaluation"}
	}
	worktree := *it.WorktreePath
	if _, e = os.Stat(worktree); e != nil {
		return v, core.Error{Kind: core.Invalid, Detail: "worktree no longer available — re-run the evaluation"}
	}
	cfg, e := skillmodel.FromValue[skillmodel.StartSkillEvalReq](v.Config)
	if e != nil {
		return v, core.Error{Kind: core.Invalid, Detail: "run config unavailable for retry"}
	}
	criteria := ""
	found := false
	for _, validation := range cfg.Validations {
		if validation.Name == base.Validation {
			criteria = validation.Criteria
			found = true
			break
		}
	}
	if !found {
		return v, core.Error{Kind: core.NotFound, Detail: "validation criteria"}
	}
	passes := min(max(cfg.ValidatorPasses, 1), 3)
	ws, e := r.o.Workspaces.Get(ctx, v.WorkspaceID)
	if e != nil {
		return v, e
	}
	pending := base
	pending.Status = "pending"
	pending.Note = "retrying…"
	previous := it.Scoring
	admitted, e := r.o.Evals.BeginValidationRetry(ctx, id, itID, index, pending)
	if e != nil {
		return v, e
	}
	if !admitted {
		return v, core.Error{Kind: core.Conflict, Detail: "evaluation changed before retry admission"}
	}
	unlock()
	locked = false
	a := r.register(id, guard)
	owned = true
	go func() {
		defer r.retire(id, a)
		defer func() { _ = recover() }()
		scores := []float64{}
		findings := []skillmodel.EvalFinding{}
		var lastSID *string
		driver := captureDriver{Manager: r.o.Manager, Roots: r.o.Roots}
		for pass := uint32(0); pass < passes; pass++ {
			if guard.IsCancelled() || r.ctx.Err() != nil {
				break
			}
			out := r.outputPath(id, it.Iter, fmt.Sprintf("val%d-retry%d", index, pass))
			prompt := skillevalcore.BuildValidationPrompt(base.Validation, criteria, out, diff)
			slotBase := base
			outcome := driver.run(r.ctx, ws, user, base.Provider, worktree, prompt, out, validationTimeout, true, guard.Flag(), liveSlot{Repo: r.o.Evals, IterID: itID, Index: index, Agent: &slotBase})
			if outcome.SessionID != nil {
				lastSID = outcome.SessionID
			}
			skillevalcore.RecordValidationPass(outcome, &scores, &findings)
		}
		if guard.IsCancelled() || r.ctx.Err() != nil {
			return
		}
		final := skillevalcore.FinishValidation(base, lastSID, scores, findings, passes)
		_ = r.completeValidationRetry(r.ctx, id, itID, index, final, previous, guard.Flag())
	}()
	return r.o.Evals.GetEval(ctx, id)
}
