package automation

import (
	"context"
	"otto/internal/chronotime"
	"otto/internal/notifications"
	"otto/internal/proof"
	"testing"
)

func TestScheduledRealProofStoresReportWithoutFabricatingPassingEvidence(t *testing.T) {
	s, o := scheduledServiceFixture(t)
	service, e := proof.New(proof.Options{Store: o.Tasks.store, Events: o.Events})
	must(t, e)
	s.o.Proof = service
	v := serviceTask(t, o.Tasks)
	v.AttachProof = true
	if e = s.preflight(v); e != nil {
		t.Fatal(e)
	}
	run, e := o.Tasks.AdmitRun(context.Background(), v, "manual")
	must(t, e)
	body := "# report\n\nactual persistence fixture\n---\nlog only, no test claim []"
	s.finishResult(v, run.ID, "manual", chronotime.Now(), executionResult{Report: &body, Attempts: 2})
	got, e := o.Tasks.GetRun(context.Background(), run.ID)
	must(t, e)
	if got.ProofPackID == nil {
		t.Fatal(got)
	}
	pack, e := service.Repository().GetPack(context.Background(), *got.ProofPackID)
	must(t, e)
	if pack.Status == proof.StatusPassed {
		t.Fatal("report alone fabricated passing test", pack)
	}
	arts, e := service.Repository().ListArtifactsMeta(context.Background(), pack.ID)
	must(t, e)
	if len(arts) != 1 || arts[0].Kind != proof.ArtifactLog || arts[0].Status != proof.ArtifactInfo {
		t.Fatal(arts)
	}
}
func TestScheduledFailuresUseActualNotificationStreakAndSuccessResets(t *testing.T) {
	s, o := scheduledServiceFixture(t)
	ctx := context.Background()
	v := serviceTask(t, o.Tasks)
	repo, e := notifications.New(o.Tasks.store)
	must(t, e)
	run := func(result executionResult) {
		t.Helper()
		row, e := o.Tasks.AdmitRun(ctx, v, "manual")
		must(t, e)
		s.finishResult(v, row.ID, "manual", chronotime.Now(), result)
	}
	run(executionResult{Failure: internal("first"), Attempts: 1})
	run(executionResult{Failure: internal("second"), Attempts: 1})
	rows, e := repo.List(ctx, 100, notifications.Access{})
	must(t, e)
	if len(rows) != 1 || rows[0].Title != "Scheduled task “"+v.Name+"” failed" || rows[0].SourceKey == nil || *rows[0].SourceKey != StreakKey("scheduled_task", v.ID) {
		t.Fatal(rows)
	}
	body := "# good []"
	run(executionResult{Report: &body, Attempts: 1})
	run(executionResult{Failure: internal("after success"), Attempts: 1})
	rows, e = repo.List(ctx, 100, notifications.Access{})
	must(t, e)
	if len(rows) != 1 || rows[0].Body != "internal: after success" {
		t.Fatal(rows)
	}
	run(executionResult{Failure: internal("quiet stop"), Canceled: true})
	rows, e = repo.List(ctx, 100, notifications.Access{})
	must(t, e)
	if rows[0].Body != "internal: after success" {
		t.Fatal("stop notified", rows)
	}
}
