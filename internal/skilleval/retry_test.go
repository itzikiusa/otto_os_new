package skilleval

import (
	"context"
	"otto/internal/skillmodel"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSourceRetryResultStorageFailureStaysPendingAndRecovers(t *testing.T) {
	r, _, v, it := ratingFixture(t)
	ctx := context.Background()
	current, e := r.o.Evals.GetIteration(ctx, it.ID)
	if e != nil {
		t.Fatal(e)
	}
	previous := current.Scoring
	pending := it.Agents[0]
	pending.Status = "pending"
	admitted, e := r.o.Evals.BeginValidationRetry(ctx, v.ID, it.ID, 0, pending)
	if e != nil || !admitted {
		t.Fatal(admitted, e)
	}
	if _, e = r.o.Store.Writer.ExecContext(ctx, `CREATE TRIGGER reject_retry_result BEFORE UPDATE OF agents_json ON skill_eval_iterations BEGIN SELECT RAISE(ABORT,'validator result unavailable'); END`); e != nil {
		t.Fatal(e)
	}
	if e = r.completeValidationRetry(ctx, v.ID, it.ID, 0, it.Agents[0], previous, &atomic.Bool{}); e != nil {
		t.Fatal(e)
	}
	saved, e := r.o.Evals.GetEval(ctx, v.ID)
	if e != nil {
		t.Fatal(e)
	}
	if saved.Status != skillmodel.EvalError || saved.Error == nil || !strings.Contains(*saved.Error, "validator result unavailable") || saved.Iterations[0].Agents[0].Status != "pending" || saved.Iterations[0].Scoring.ProofStatus != "pending" || saved.CompositeScore != nil || r.iterationGate(ctx, saved, saved.Iterations[0]).Allowed {
		t.Fatal(saved)
	}
	assertRatingCommands(t, *saved.Iterations[0].Scoring)
	if _, e = r.o.Store.Writer.ExecContext(ctx, `DROP TRIGGER reject_retry_result`); e != nil {
		t.Fatal(e)
	}
	admitted, e = r.o.Evals.BeginValidationRetry(ctx, v.ID, it.ID, 0, pending)
	if e != nil || !admitted {
		t.Fatal(admitted, e)
	}
	if e = r.completeValidationRetry(ctx, v.ID, it.ID, 0, it.Agents[0], previous, &atomic.Bool{}); e != nil {
		t.Fatal(e)
	}
	saved, e = r.o.Evals.GetEval(ctx, v.ID)
	if e != nil {
		t.Fatal(e)
	}
	if saved.Status != skillmodel.EvalDone || saved.Iterations[0].Agents[0].Status != "done" || saved.Iterations[0].Scoring.ProofStatus == "pending" || saved.CompositeScore == nil {
		t.Fatal(saved)
	}
	assertRatingCommands(t, *saved.Iterations[0].Scoring)
}
func TestRetryClaimsWholeValidationSlotBeforePreparationAndReleasesOnErrors(t *testing.T) {
	r, u, v, it := ratingFixture(t)
	ctx := context.Background()
	guard, ok := r.registry.Claim(v.ID + ":retry:validation")
	if !ok {
		t.Fatal("lease")
	}
	if _, e := r.RetryValidation(ctx, u, v.ID, it.ID, 0); e == nil || !strings.Contains(e.Error(), "this agent retry is already running") {
		t.Fatal(e)
	}
	guard.Release()
	if _, e := r.RetryValidation(ctx, u, v.ID, it.ID, ^uint64(0)); e == nil || !strings.Contains(e.Error(), "validation") {
		t.Fatal(e)
	}
	if r.hasLive(v.ID) {
		t.Fatal("failed admission leaked lease")
	}
	if _, e := r.RetryValidation(ctx, u, v.ID, it.ID, 0); e == nil || !strings.Contains(e.Error(), "worktree no longer available") {
		t.Fatal(e)
	}
	if r.hasLive(v.ID) {
		t.Fatal("missing worktree leaked lease")
	}
}
