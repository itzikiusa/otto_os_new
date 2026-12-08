package automation

import (
	"context"
	"encoding/json"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/core"
	"strings"
	"sync"
	"testing"
	"time"
)

func goalFixture(t *testing.T) (*GoalLoopsRepo, GoalLoop) {
	t.Helper()
	_, s := scheduledFixture(t)
	r := NewGoalLoopsRepo(s)
	v, e := r.Create(context.Background(), NewGoalLoop{WorkspaceID: "ws", Name: "Goal", RepoPath: "/private/fixture", CreatedBy: "u", Definition: GoalLoopDefinition{Title: "Make it stream", AcceptanceCriteria: []AcceptanceCriterion{}}, Limits: DefaultGoalLoopLimits(), Config: DefaultGoalLoopConfig()})
	must(t, e)
	return r, v
}
func TestGoalDomainDefaultsRevisionsAndHumanPolicy(t *testing.T) {
	var d GoalLoopDefinition
	must(t, json.Unmarshal([]byte(`{"title":"Goal","acceptance_criteria":[{"id":"h","text":"Human check","verify":"Inspect output","verify_kind":"human"}]}`), &d))
	l := GoalLoopLedger{}
	e := GoalLoopEvaluation{ProgressPct: 100, Verdict: "achieved", Criteria: []EvalCriterion{{ID: "h", Met: true, Evidence: "model claims done"}}}
	ReconcileHuman(d, l, &e)
	if e.Criteria[0].Met || e.Verdict != "blocked" || e.ProgressPct != 0 {
		t.Fatal(e)
	}
	l.Verifications = []GoalHumanVerification{{CriterionID: "h", CriterionRevision: d.AcceptanceCriteria[0].Revision(), VerifiedBy: "human-id", Evidence: "Saw it", VerifiedAt: chronotime.Now()}}
	ReconcileHuman(d, l, &e)
	if !e.Criteria[0].Met || e.Criteria[0].Evidence != "Verified by human-id: Saw it" {
		t.Fatal(e)
	}
	d.AcceptanceCriteria[0].Text = "Different check"
	ReconcileHuman(d, l, &e)
	if e.Criteria[0].Met {
		t.Fatal(e)
	}
	for _, status := range []*string{nil, pointer("partial"), pointer("failed")} {
		if !MissingRequiredProof(true, status) {
			t.Fatal(status)
		}
	}
	if MissingRequiredProof(true, pointer("passed")) || MissingRequiredProof(false, nil) {
		t.Fatal("proof policy")
	}
	e.Criteria[0].Met = false
	if RecordProgress(&l, e) || !RecordProgress(&l, e) {
		t.Fatal(l)
	}
	e.Criteria[0].Evidence = "different"
	if RecordProgress(&l, e) {
		t.Fatal(l)
	}
	var c AcceptanceCriterion
	must(t, json.Unmarshal([]byte(`{"id":"a","text":"<>&","verify":"x"}`), &c))
	if c.VerifyKind != "manual" || c.Revision() != `{"id":"a","text":"<>&","verify":"x","verify_kind":"manual","verify_cmd":null}` {
		t.Fatal(c, c.Revision())
	}
	cfg := DefaultGoalLoopConfig()
	lim := DefaultGoalLoopLimits()
	if cfg.AllowCommits || cfg.Mode != "build" || len(cfg.Executors) != 1 || cfg.Planner.Model != "sonnet" || cfg.Digester.Model != "haiku" || lim.MaxIterations != 5 || lim.MaxAttemptsPerExecutor != 3 {
		t.Fatal(cfg, lim)
	}
	for _, s := range []string{"succeeded", "exhausted", "failed", "stopped"} {
		v, ok := ParseGoalLoopStatus(s)
		if !ok || !v.IsTerminal() {
			t.Fatal(s)
		}
	}
	if _, ok := ParseGoalLoopStatus("unknown"); ok {
		t.Fatal("invalid status")
	}
}
func TestGoalReconcileDeduplicatesAndProgressSignatureSorted(t *testing.T) {
	d := GoalLoopDefinition{AcceptanceCriteria: []AcceptanceCriterion{{ID: "a", VerifyKind: "agent"}, {ID: "h", VerifyKind: "human"}}}
	e := GoalLoopEvaluation{Verdict: "achieved", Criteria: []EvalCriterion{{ID: "outside", Met: true}, {ID: "a", Met: false, Evidence: " one "}, {ID: "a", Met: true}}}
	l := GoalLoopLedger{}
	ReconcileHuman(d, l, &e)
	if len(e.Criteria) != 2 || e.Criteria[0].Met || e.Criteria[1].Evidence != "Awaiting human verification" || e.Verdict != "continue" {
		t.Fatal(e)
	}
	if RecordProgress(&l, e) {
		t.Fatal(l)
	}
	e.Criteria[0], e.Criteria[1] = e.Criteria[1], e.Criteria[0]
	if !RecordProgress(&l, e) {
		t.Fatal(l)
	}
}
func TestGoalCreateIterationsAndStableRoleSlots(t *testing.T) {
	r, v := goalFixture(t)
	ctx := context.Background()
	if v.Status != GoalDraft || v.Phase != PhaseDone || v.IterationsStarted != 0 {
		t.Fatal(v)
	}
	n, e := r.BumpIterationsStarted(ctx, v.ID)
	must(t, e)
	if n != 1 {
		t.Fatal(n)
	}
	it, e := r.AddIteration(ctx, v.ID, v.WorkspaceID, 1, "in", v.Config.Executors)
	must(t, e)
	if len(it.Agents) != 1 || it.Agents[0].Status != "pending" {
		t.Fatal(it)
	}
	a := it.Agents[0]
	a.Status = "running"
	a.SessionID = pointer("s0")
	must(t, r.SetIterAgentAt(ctx, it.ID, 0, a))
	a.Name = "Planner"
	index, e := r.AppendIterAgent(ctx, it.ID, a)
	must(t, e)
	if index != 1 {
		t.Fatal(index)
	}
	must(t, r.SetIterAgentAt(ctx, it.ID, 99, a))
	detail, e := r.GetDetail(ctx, v.ID)
	must(t, e)
	if len(detail.Iterations) != 1 || len(detail.Iterations[0].Agents) != 2 || detail.Iterations[0].Agents[0].Name != "Executor" || *detail.Iterations[0].Agents[1].SessionID != "s0" {
		t.Fatal(detail)
	}
	must(t, r.SetPhase(ctx, v.ID, PhaseExecuting))
	must(t, r.SetContextDigest(ctx, v.ID, "digest"))
	must(t, r.SetBranch(ctx, v.ID, "branch", "/private/tree", "base"))
	must(t, r.SetLimits(ctx, v.ID, v.Limits))
	rows, e := r.ListByWorkspace(ctx, "ws")
	must(t, e)
	if len(rows) != 1 || *rows[0].Branch != "branch" {
		t.Fatal(rows)
	}
	must(t, r.Delete(ctx, v.ID))
	_, e = r.Get(ctx, v.ID)
	kind(t, e, core.NotFound)
	_, e = r.GetIteration(ctx, v.ID, 1)
	kind(t, e, core.NotFound)
}
func TestGoalSummaryKeepsOnlyNewestBodies(t *testing.T) {
	r, v := goalFixture(t)
	ctx := context.Background()
	for i := uint32(1); i <= 3; i++ {
		it, e := r.AddIteration(ctx, v.ID, v.WorkspaceID, i, fmt.Sprint("in", i), v.Config.Executors)
		must(t, e)
		must(t, r.SetIterPlan(ctx, it.ID, fmt.Sprint("plan", i)))
		must(t, r.SetIterContextOut(ctx, it.ID, fmt.Sprint("out", i)))
	}
	d, e := r.GetDetailSummary(ctx, v.ID)
	must(t, e)
	if len(d.Iterations) != 3 {
		t.Fatal(d)
	}
	for _, it := range d.Iterations[:2] {
		if it.Plan != "" || it.ContextIn != "" || it.ContextOut != "" || len(it.Agents) != 1 {
			t.Fatal(it)
		}
	}
	if d.Iterations[2].Plan != "plan3" {
		t.Fatal(d)
	}
	one, e := r.GetIteration(ctx, v.ID, 1)
	must(t, e)
	if one.Plan != "plan1" || one.ContextIn != "in1" {
		t.Fatal(one)
	}
}
func TestGoalTerminalCASAndNoDoubleBank(t *testing.T) {
	r, v := goalFixture(t)
	ctx := context.Background()
	started, err := chronotime.FromTime(time.Now().Add(-100 * time.Second))
	must(t, err)
	ok, e := r.MarkRunning(ctx, v.ID, started)
	must(t, e)
	if !ok {
		t.Fatal("not started")
	}
	must(t, r.Finalize(ctx, v.ID, GoalSucceeded, pointer("ok"), nil))
	ok, e = r.PauseRunning(ctx, v.ID)
	must(t, e)
	if ok {
		t.Fatal("late pause won")
	}
	ok, e = r.MarkRunning(ctx, v.ID, chronotime.Now())
	must(t, e)
	if ok {
		t.Fatal("revived terminal")
	}
	got, e := r.Get(ctx, v.ID)
	must(t, e)
	if got.Status != GoalSucceeded || got.ElapsedSecs < 99 || got.ElapsedSecs > 102 || got.RunStartedAt != nil {
		t.Fatal(got)
	}
	v2, e := r.Create(ctx, NewGoalLoop{WorkspaceID: "ws", Name: "second", Definition: v.Definition, Config: v.Config, Limits: v.Limits})
	must(t, e)
	ok, e = r.MarkRunning(ctx, v2.ID, started)
	must(t, e)
	if !ok {
		t.Fatal("not started")
	}
	ok, e = r.PauseRunning(ctx, v2.ID)
	must(t, e)
	if !ok {
		t.Fatal("not paused")
	}
	must(t, r.Finalize(ctx, v2.ID, GoalBlocked, pointer("q"), nil))
	got, e = r.Get(ctx, v2.ID)
	must(t, e)
	if got.ElapsedSecs < 99 || got.ElapsedSecs > 102 || got.Status != GoalBlocked {
		t.Fatal(got)
	}
}
func TestGoalControllerCannotRevivePausedAndRecoverySkipsUserPause(t *testing.T) {
	r, v := goalFixture(t)
	ctx := context.Background()
	must(t, r.UpdateRuntime(ctx, v.ID, GoalRunning, PhasePlanning, 1, 0))
	ok, e := r.UpdateRunningRuntime(ctx, v.ID, PhaseEvaluating, 1, 40)
	must(t, e)
	if !ok {
		t.Fatal("not updated")
	}
	must(t, r.UpdateRuntime(ctx, v.ID, GoalPaused, PhaseEvaluating, 1, 40))
	ok, e = r.UpdateRunningRuntime(ctx, v.ID, PhaseDigesting, 1, 40)
	must(t, e)
	if ok {
		t.Fatal("revived paused")
	}
	rows, e := r.FailRunning(ctx, "interrupted")
	must(t, e)
	if len(rows) != 0 {
		t.Fatal(rows)
	}
	after, e := r.Get(ctx, v.ID)
	must(t, e)
	if after.Error != nil || after.FinishedAt != nil || after.Phase != PhaseEvaluating {
		t.Fatal(after)
	}
	ok, e = r.MarkRunning(ctx, v.ID, chronotime.Now())
	must(t, e)
	if !ok {
		t.Fatal("not resumed")
	}
	rows, e = r.FailRunning(ctx, "first")
	must(t, e)
	if len(rows) != 1 || rows[0].Status != GoalRunning {
		t.Fatal(rows)
	}
	first, e := r.Get(ctx, v.ID)
	must(t, e)
	rows, e = r.FailRunning(ctx, "second")
	must(t, e)
	if len(rows) != 0 {
		t.Fatal(rows)
	}
	last, e := r.Get(ctx, v.ID)
	must(t, e)
	if *last.Error != "first" || !last.FinishedAt.Equal(*first.FinishedAt) {
		t.Fatal(last)
	}
}
func TestGoalRecoveryBanksLastAliveAndKeepsBlockedLedger(t *testing.T) {
	r, v := goalFixture(t)
	ctx := context.Background()
	l := GoalLoopLedger{ResumeEvaluationIteration: pointer(uint32(1)), Questions: []GoalQuestion{{ID: "q", Question: "Which?", Answer: pointer("existing"), AnsweredBy: pointer("user")}}}
	must(t, r.SetLedger(ctx, v.ID, l))
	must(t, r.EditLedger(ctx, v.ID, func(l *GoalLoopLedger) error { l.NextAction = "Evaluate retried work"; return nil }))
	start, err := chronotime.FromTime(time.Now().Add(-12 * time.Hour))
	must(t, err)
	lastAlive, err := chronotime.FromTime(time.Now().Add(-10 * time.Hour))
	must(t, err)
	ok, e := r.MarkRunning(ctx, v.ID, start)
	must(t, e)
	if !ok {
		t.Fatal("not started")
	}
	_, e = r.store.Writer.Exec(`UPDATE goal_loops SET updated_at=? WHERE id=?`, lastAlive.RFC3339(), v.ID)
	must(t, e)
	it, e := r.AddIteration(ctx, v.ID, v.WorkspaceID, 1, "", v.Config.Executors)
	must(t, e)
	rows, e := r.FailRunning(ctx, "restart")
	must(t, e)
	if len(rows) != 1 {
		t.Fatal(rows)
	}
	after, e := r.Get(ctx, v.ID)
	must(t, e)
	if after.ElapsedSecs < 7190 || after.ElapsedSecs > 7210 || after.Ledger.ResumeEvaluationIteration == nil || *after.Ledger.ResumeEvaluationIteration != 1 || len(after.Ledger.Questions) != 1 {
		t.Fatal(after)
	}
	iteration, e := r.GetIteration(ctx, v.ID, 1)
	must(t, e)
	if iteration.Status != "error" || iteration.FinishedAt == nil {
		t.Fatal(it, iteration)
	}
	must(t, r.UpdateRuntime(ctx, v.ID, GoalBlocked, PhaseDone, 1, 50))
	_, e = r.FailRunning(ctx, "restart again")
	must(t, e)
	after, e = r.Get(ctx, v.ID)
	must(t, e)
	if after.Status != GoalBlocked || len(after.Ledger.Questions) != 1 {
		t.Fatal(after)
	}
	if InterruptedWindowSecs(chronotime.Now(), start, chronotime.Now()) != 0 {
		t.Fatal("negative time")
	}
}
func TestGoalLedgerConcurrentEditsRollbackSettingsAndIterationUpdates(t *testing.T) {
	r, v := goalFixture(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if e := r.EditLedger(ctx, v.ID, func(l *GoalLoopLedger) error {
				l.Questions = append(l.Questions, GoalQuestion{ID: fmt.Sprint(i)})
				return nil
			}); e != nil {
				t.Error(e)
			}
		}(i)
	}
	wg.Wait()
	after, e := r.Get(ctx, v.ID)
	must(t, e)
	if len(after.Ledger.Questions) != 8 {
		t.Fatal(after)
	}
	e = r.EditLedger(ctx, v.ID, func(l *GoalLoopLedger) error {
		l.Questions = nil
		return core.Error{Kind: core.Invalid, Detail: "refused"}
	})
	kind(t, e, core.Invalid)
	after, e = r.Get(ctx, v.ID)
	must(t, e)
	if len(after.Ledger.Questions) != 8 {
		t.Fatal(after)
	}
	_, e = r.store.Writer.Exec(`CREATE TRIGGER fail_goal_patch BEFORE UPDATE OF limits_json ON goal_loops BEGIN SELECT RAISE(ABORT,'private failure'); END`)
	must(t, e)
	e = r.UpdateSettings(ctx, v.ID, pointer("must rollback"), &v.Limits, &v.Config)
	if e == nil {
		t.Fatal("accepted trigger")
	}
	after, e = r.Get(ctx, v.ID)
	must(t, e)
	if after.Name != "Goal" {
		t.Fatal(after)
	}
	it, e := r.AddIteration(ctx, v.ID, v.WorkspaceID, 1, "in", v.Config.Executors)
	must(t, e)
	eval := GoalLoopEvaluation{ProgressPct: 30, Verdict: "continue"}
	must(t, r.SetIterEvaluation(ctx, it.ID, eval))
	must(t, r.UpdateIterationStatus(ctx, it.ID, "done", true))
	must(t, r.UpdateIterationStatus(ctx, it.ID, "done", false))
	got, e := r.GetIteration(ctx, v.ID, 1)
	must(t, e)
	if got.Evaluation == nil || got.Evaluation.ProgressPct != 30 || got.FinishedAt == nil {
		t.Fatal(got)
	}
}
func TestGoalMalformedStoredIterationFallbackAndDefinitionFailure(t *testing.T) {
	r, v := goalFixture(t)
	ctx := context.Background()
	it, e := r.AddIteration(ctx, v.ID, v.WorkspaceID, 1, "", v.Config.Executors)
	must(t, e)
	_, e = r.store.Writer.Exec(`UPDATE goal_loop_iterations SET agents_json='broken',evaluation_json='broken' WHERE id=?`, it.ID)
	must(t, e)
	got, e := r.GetIteration(ctx, v.ID, 1)
	must(t, e)
	if len(got.Agents) != 0 || got.Evaluation != nil {
		t.Fatal(got)
	}
	_, e = r.store.Writer.Exec(`UPDATE goal_loops SET phase='future',definition_json='{}' WHERE id=?`, v.ID)
	must(t, e)
	_, e = r.Get(ctx, v.ID)
	if e == nil || !strings.Contains(e.Error(), "bad definition_json") {
		t.Fatal(e)
	}
}
