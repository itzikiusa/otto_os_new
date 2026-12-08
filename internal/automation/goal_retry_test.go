package automation

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestGoalRetrySpentBudgetPreservesApprovalsAndResult(t *testing.T) {
	service, repo, _, loop := goalServiceFixture(t)
	ctx := context.Background()
	must(t, repo.UpdateRuntime(ctx, loop.ID, GoalBlocked, PhaseDone, 1, 50))
	_, e := repo.AddIteration(ctx, loop.ID, loop.WorkspaceID, 1, "", loop.Config.Executors)
	must(t, e)
	ledger := loop.Ledger
	ledger.ReviewPassed = true
	ledger.Verifications = []GoalHumanVerification{{CriterionID: "human", Evidence: "accepted by owner"}}
	must(t, repo.SetLedger(ctx, loop.ID, ledger))
	loop.Limits.MaxRuntimeSecs = 0
	must(t, repo.SetLimits(ctx, loop.ID, loop.Limits))
	output := goalExecutorOutPath(service.o.Roles.o.TempDir, loop.ID, 1, 0)
	must(t, os.WriteFile(output, []byte(`{"summary":"prior work"}`), 0600))
	if e = service.RetryExecutor(ctx, loop.ID, 1, 0); e == nil || !strings.Contains(e.Error(), "no runtime left") {
		t.Fatal(e)
	}
	fresh, e := repo.Get(ctx, loop.ID)
	must(t, e)
	if !fresh.Ledger.ReviewPassed || len(fresh.Ledger.Verifications) != 1 || fresh.Ledger.ResumeEvaluationIteration != nil {
		t.Fatal(fresh.Ledger)
	}
	raw, e := os.ReadFile(output)
	must(t, e)
	if string(raw) != `{"summary":"prior work"}` {
		t.Fatal(string(raw))
	}
}

func TestGoalRetryMissingPromptLeavesAcceptedEvidenceUntouched(t *testing.T) {
	service, repo, _, loop := goalServiceFixture(t)
	ctx := context.Background()
	must(t, repo.UpdateRuntime(ctx, loop.ID, GoalBlocked, PhaseDone, 1, 50))
	iter, e := repo.AddIteration(ctx, loop.ID, loop.WorkspaceID, 1, "", loop.Config.Executors)
	must(t, e)
	evaluation := GoalLoopEvaluation{Verdict: "achieved", Rationale: "prior evidence"}
	must(t, repo.SetIterEvaluation(ctx, iter.ID, evaluation))
	ledger := loop.Ledger
	ledger.ReviewPassed = true
	must(t, repo.SetLedger(ctx, loop.ID, ledger))
	if e = service.RetryExecutor(ctx, loop.ID, 1, 0); e == nil || !strings.Contains(e.Error(), "executor prompt (nothing to retry)") {
		t.Fatal(e)
	}
	fresh, e := repo.Get(ctx, loop.ID)
	must(t, e)
	row, e := repo.GetIteration(ctx, loop.ID, 1)
	must(t, e)
	if !fresh.Ledger.ReviewPassed || fresh.Ledger.ResumeEvaluationIteration != nil || row.Evaluation == nil || row.Evaluation.Verdict != "achieved" {
		t.Fatal(fresh.Ledger, row.Evaluation)
	}
	if service.ActiveLoops() != 0 {
		t.Fatal("invalid retry admitted work")
	}
}

func TestGoalRetryValidationPrecedesAnyExecution(t *testing.T) {
	service, repo, _, loop := goalServiceFixture(t)
	ctx := context.Background()
	if e := service.RetryExecutor(ctx, loop.ID, 1, 0); e == nil || !strings.Contains(e.Error(), "only retry an executor while the loop is blocked") {
		t.Fatal(e)
	}
	must(t, repo.UpdateRuntime(ctx, loop.ID, GoalBlocked, PhaseDone, 2, 50))
	_, e := repo.AddIteration(ctx, loop.ID, loop.WorkspaceID, 1, "", loop.Config.Executors)
	must(t, e)
	if e = service.RetryExecutor(ctx, loop.ID, 1, 9); e == nil || !strings.Contains(e.Error(), "not found: executor") {
		t.Fatal(e)
	}
	if e = service.RetryExecutor(ctx, loop.ID, 1, 0); e == nil || !strings.Contains(e.Error(), "only the current iteration") {
		t.Fatal(e)
	}
	h := NewGoalControl()
	service.registry().replace(loop.ID, h)
	if e = service.RetryExecutor(ctx, loop.ID, 1, 0); e == nil || !strings.Contains(e.Error(), "still active or stopping") {
		t.Fatal(e)
	}
	service.registry().deregister(loop.ID, h)
}
