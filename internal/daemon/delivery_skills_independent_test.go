package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/skillmodel"
	"otto/internal/skillrepo"
	"otto/internal/state"
	"otto/internal/workflows"
	"otto/internal/workspaces"
	"reflect"
	"testing"
	"time"
)

func TestIndependentApplicationSkillRecoveryOrderAndSharedDelivery(t *testing.T) {
	ctx := context.Background()
	var old bootRecoveryRows
	var wid, uid, evalID, reviewID string
	f := integrated(t, func(db *state.Store, _ *BootOptions) {
		u, _ := seedAccount(t, &bootFixture{store: db}, "private-skill-recovery", true)
		uid = u.ID
		ws, e := workspaces.New(db).Create(ctx, "private skill recovery", t.TempDir(), uid)
		bootRecoveryMust(t, e)
		wid = ws.ID
		old = seedBootRecoveryRows(t, db, wid, uid, false)
		installBootRecoveryJournal(t, db, old)
		ev, e := skillrepo.NewEvals(db).CreateEval(ctx, wid, "private", "unexecuted", "claude", 1, map[string]any{})
		bootRecoveryMust(t, e)
		evalID = ev.ID
		rv, e := skillrepo.NewReviews(db).Create(ctx, wid, "private", "private", "solo", "", &uid)
		bootRecoveryMust(t, e)
		reviewID = rv.ID
		bootRecoveryMust(t, skillrepo.NewReviews(db).SetAgents(ctx, rv.ID, []skillmodel.SkillReviewAgent{{Name: "private", Status: "pending"}}))
		_, e = db.Writer.Exec("CREATE TRIGGER private_eval_recovery_journal AFTER UPDATE OF status ON skill_evals WHEN NEW.id=" + bootRecoveryQuote(evalID) + " AND NEW.status='error' BEGIN INSERT INTO private_boot_recovery_journal(phase)VALUES('eval');END;CREATE TRIGGER private_skill_review_recovery_journal AFTER UPDATE OF status ON skill_reviews WHEN NEW.id=" + bootRecoveryQuote(reviewID) + " AND NEW.status='error' BEGIN INSERT INTO private_boot_recovery_journal(phase)VALUES('skillreview');END;CREATE TRIGGER private_skill_workflow_barrier BEFORE UPDATE OF status ON workflow_runs WHEN NEW.id=" + bootRecoveryQuote(old.workflow) + " AND NEW.status='running' BEGIN SELECT CASE WHEN EXISTS(SELECT 1 FROM skill_evals WHERE id=" + bootRecoveryQuote(evalID) + " AND status='running') OR EXISTS(SELECT 1 FROM skill_reviews WHERE id=" + bootRecoveryQuote(reviewID) + " AND status='running') THEN RAISE(ABORT,'skills unsettled before workflow') END;END")
		bootRecoveryMust(t, e)
	})
	if f.app.delivery == nil || f.app.automation.delivery != f.app.delivery {
		t.Fatal("root sender not shared")
	}
	workflowOptions := reflect.ValueOf(f.app.workflows.service).Elem().FieldByName("o")
	if workflowOptions.FieldByName("Delivery").Pointer() != reflect.ValueOf(f.app.delivery).Pointer() {
		t.Fatal("workflow borrows different sender")
	}
	if workflowOptions.FieldByName("Proof").Pointer() != reflect.ValueOf(f.app.proof.service).Pointer() {
		t.Fatal("workflow borrows different Proof authority")
	}
	bootRecoveryMust(t, f.app.startBackground(ctx))
	deadline := time.Now().Add(4 * time.Second)
	for {
		row, e := workflows.NewStore(f.store).GetRun(ctx, old.workflow)
		bootRecoveryMust(t, e)
		if row.Status == workflows.RunSuccess && row.ProofPackID != nil {
			if _, e := f.app.proof.service.Repository().GetPack(ctx, *row.ProofPackID); e != nil {
				t.Fatal("actual shared Proof repository lacks linked pack", e)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("workflow failed skill barrier", row.Status, row.Error)
		}
		time.Sleep(5 * time.Millisecond)
	}
	want := []string{"run", "review", "eval", "skillreview", "personal", "api", "goal", "swarm", "scheduled", "workflow"}
	if got := bootRecoveryJournal(t, f.store); !reflect.DeepEqual(got, want) {
		t.Fatal("source recovery order", got, want)
	}
	ev, e := skillrepo.NewEvals(f.store).GetEval(ctx, evalID)
	bootRecoveryMust(t, e)
	if ev.Status != skillmodel.EvalError || ev.Error == nil || *ev.Error != "Interrupted by a daemon restart — re-run the evaluation." {
		t.Fatal(ev)
	}
	rv, e := skillrepo.NewReviews(f.store).Get(ctx, reviewID)
	bootRecoveryMust(t, e)
	if rv.Status != "error" || len(rv.Agents) != 1 || rv.Agents[0].Status != "error" {
		t.Fatal(rv)
	}
	fresh, e := skillrepo.NewEvals(f.store).CreateEval(ctx, wid, "fresh", "unexecuted", "claude", 1, map[string]any{})
	bootRecoveryMust(t, e)
	bootRecoveryMust(t, f.app.startBackground(ctx))
	fresh, e = skillrepo.NewEvals(f.store).GetEval(ctx, fresh.ID)
	bootRecoveryMust(t, e)
	if fresh.Status != skillmodel.EvalRunning {
		t.Fatal("second startup reaped fresh evaluation")
	}
	f.app.automation.Close()
	if got := f.app.delivery.Deliver(ctx, wid, nil, "none", json.RawMessage(`{"type":"none"}`), "", ""); got.Error != nil {
		t.Fatal("automation borrower closed shared sender", got)
	}
	f.app.Close()
	if got := f.app.delivery.Deliver(ctx, wid, nil, "none", json.RawMessage(`{"type":"none"}`), "", ""); got.Error == nil {
		t.Fatal("root did not close owned sender")
	}
	if e = f.store.Reader.PingContext(ctx); e != nil {
		t.Fatal("root closed borrowed Store", e)
	}
}

func TestIndependentApplicationSkillEvalFailureWarnsAndContinues(t *testing.T) {
	ctx := context.Background()
	var evalID, reviewID string
	f := integrated(t, func(db *state.Store, _ *BootOptions) {
		u, _ := seedAccount(t, &bootFixture{store: db}, "private-skill-warn", true)
		ws, e := workspaces.New(db).Create(ctx, "private skill warn", t.TempDir(), u.ID)
		bootRecoveryMust(t, e)
		ev, e := skillrepo.NewEvals(db).CreateEval(ctx, ws.ID, "private", "unexecuted", "claude", 1, map[string]any{})
		bootRecoveryMust(t, e)
		evalID = ev.ID
		rv, e := skillrepo.NewReviews(db).Create(ctx, ws.ID, "private", "private", "solo", "", &u.ID)
		bootRecoveryMust(t, e)
		reviewID = rv.ID
		_, e = db.Writer.Exec("CREATE TRIGGER private_fail_skill_eval_recovery BEFORE UPDATE OF status ON skill_evals WHEN NEW.id=" + bootRecoveryQuote(evalID) + " BEGIN SELECT RAISE(ABORT,'private deliberate evaluation failure');END")
		bootRecoveryMust(t, e)
	})
	bootRecoveryMust(t, f.app.startBackground(ctx))
	ev, e := skillrepo.NewEvals(f.store).GetEval(ctx, evalID)
	bootRecoveryMust(t, e)
	if ev.Status != skillmodel.EvalRunning {
		t.Fatal("deliberate failed recovery changed evaluation", ev.Status)
	}
	rv, e := skillrepo.NewReviews(f.store).Get(ctx, reviewID)
	bootRecoveryMust(t, e)
	if rv.Status != "error" {
		t.Fatal("warning suppressed later skill review recovery", rv.Status)
	}
	if !f.app.bootRecovered {
		t.Fatal("warning-only failure made recovery fatal")
	}
	if f.app.sessions.LiveCount() != 0 {
		t.Fatal("private warning fixture spawned child")
	}
}
