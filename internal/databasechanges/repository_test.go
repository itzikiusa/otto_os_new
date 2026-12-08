package databasechanges

import (
	"context"
	"errors"
	"otto/internal/core"
	"otto/internal/state"
	"path/filepath"
	"testing"
)

func fixture(t *testing.T) *Repository {
	t.Helper()
	s, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	return NewRepository(s)
}
func input() Input {
	return Input{Title: "Add column", Script: "ALTER TABLE t ADD x int", Targets: []Target{{ConnectionID: "conn", Node: "db:shop"}}}
}
func snapshots() []Snapshot {
	return []Snapshot{{Target: input().Targets[0], Environment: "prod", PolicyRevision: 2, ConnectionFingerprint: "native-credential-digest"}}
}
func approved(t *testing.T, r *Repository) Change {
	t.Helper()
	ctx := context.Background()
	c, e := r.Create(ctx, input(), "author", "author")
	if e != nil {
		t.Fatal(e)
	}
	c, e = r.Validate(ctx, c, "executor", snapshots(), "author", "author")
	if e != nil {
		t.Fatal(e)
	}
	c, e = r.Transition(ctx, c, "awaiting_review", "author", "author", "")
	if e != nil {
		t.Fatal(e)
	}
	c, e = r.Transition(ctx, c, "approved", "reviewer", "reviewer", "")
	if e != nil {
		t.Fatal(e)
	}
	return c
}
func TestIndependentApprovalCannotBeBypassedByImpersonation(t *testing.T) {
	r := fixture(t)
	ctx := context.Background()
	c, e := r.Create(ctx, input(), "author", "root")
	if e != nil {
		t.Fatal(e)
	}
	c, e = r.Validate(ctx, c, "executor", snapshots(), "author", "root")
	if e != nil {
		t.Fatal(e)
	}
	c, e = r.Transition(ctx, c, "awaiting_review", "author", "root", "")
	if e != nil {
		t.Fatal(e)
	}
	for _, p := range [][2]string{{"author", "author"}, {"reviewer", "root"}, {"root", "root"}, {"reviewer", "author"}} {
		if _, e = r.Transition(ctx, c, "approved", p[0], p[1], ""); func() bool { var ce core.Error; return !errors.As(e, &ce) || ce.Kind != core.Forbidden }() {
			t.Fatal("impersonatedapproval", p)
		}
	}
	c, e = r.Transition(ctx, c, "approved", "reviewer", "reviewer", "")
	if e != nil || c.Status != "approved" {
		t.Fatal(c, e)
	}
}
func TestRevisionErasesApprovalAndStaleClaimFails(t *testing.T) {
	r := fixture(t)
	ctx := context.Background()
	c := approved(t, r)
	i := input()
	i.Script += "; DROP TABLE t"
	v, e := r.Revise(ctx, c, i, "author", "author")
	if e != nil || v.Revision != 2 || v.ApprovalHash != nil {
		t.Fatal(v, e)
	}
	if _, e = r.Claim(ctx, c, snapshots(), "executor", "executor"); e == nil {
		t.Fatal("staleclaim")
	}
}
func TestCredentialsTargetsExecutorHashBound(t *testing.T) {
	r := fixture(t)
	ctx := context.Background()
	c := approved(t, r)
	s := snapshots()
	s[0].ConnectionFingerprint = "new-secret"
	if _, e := r.Claim(ctx, c, s, "executor", "executor"); e == nil {
		t.Fatal("credential")
	}
	s = snapshots()
	s[0].PolicyRevision++
	if _, e := r.Claim(ctx, c, s, "executor", "executor"); e == nil {
		t.Fatal("policy")
	}
	if _, e := r.Claim(ctx, c, snapshots(), "reviewer", "reviewer"); e == nil {
		t.Fatal("executor")
	}
}
func TestCompetingClaimsUnknownLocksAndReconciliation(t *testing.T) {
	r := fixture(t)
	ctx := context.Background()
	a, b := approved(t, r), approved(t, r)
	attempts, e := r.Claim(ctx, a, snapshots(), "executor", "executor")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.Claim(ctx, a, snapshots(), "executor", "executor"); e == nil {
		t.Fatal("duplicate")
	}
	if _, e = r.Claim(ctx, b, snapshots(), "executor", "executor"); e == nil {
		t.Fatal("competing")
	}
	current, e := r.Get(ctx, b.ID)
	if e != nil {
		t.Fatal(e)
	}
	if current.Status != "approved" {
		t.Fatal("claimrollback", current)
	}
	if e = r.StartAttempt(ctx, attempts[0].ID); e != nil {
		t.Fatal(e)
	}
	if e = r.FinishAttempt(ctx, attempts[0].ID, false, nil); e != nil {
		t.Fatal(e)
	}
	v, e := r.Finish(ctx, a.ID, "executor", "executor")
	if e != nil || v.Status != "outcome_unknown" {
		t.Fatal(v, e)
	}
	if _, e = r.Claim(ctx, b, snapshots(), "executor", "executor"); e == nil {
		t.Fatal("unknownlock")
	}
	v, e = r.Reconcile(ctx, v, attempts[0].ID, "failed", "Inspected schema: column absent", "executor", "executor")
	if e != nil || v.Status != "failed" {
		t.Fatal(v, e)
	}
	if _, e = r.Claim(ctx, b, snapshots(), "executor", "executor"); e != nil {
		t.Fatal(e)
	}
}
func TestRecoveryNeverRequeuesSentAndCancelsUnsent(t *testing.T) {
	for _, sent := range []bool{false, true} {
		t.Run(map[bool]string{false: "unsent", true: "sent"}[sent], func(t *testing.T) {
			r := fixture(t)
			ctx := context.Background()
			c := approved(t, r)
			a, e := r.Claim(ctx, c, snapshots(), "executor", "executor")
			if e != nil {
				t.Fatal(e)
			}
			if sent {
				if e = r.StartAttempt(ctx, a[0].ID); e != nil {
					t.Fatal(e)
				}
			}
			n, e := r.RecoverInterrupted(ctx)
			if e != nil || n != 1 {
				t.Fatal(n, e)
			}
			n, e = r.RecoverInterrupted(ctx)
			if e != nil || n != 0 {
				t.Fatal(n, e)
			}
			list, e := r.Attempts(ctx, c.ID)
			if e != nil {
				t.Fatal(e)
			}
			want := "cancelled"
			if sent {
				want = "outcome_unknown"
			}
			if list[0].State != want {
				t.Fatal(list)
			}
			if e = r.StartAttempt(ctx, a[0].ID); e == nil {
				t.Fatal("replay")
			}
			if !sent {
				v, e := r.Get(ctx, c.ID)
				if e != nil || v.Status != "failed" {
					t.Fatal(v, e)
				}
				next := approved(t, r)
				if _, e = r.Claim(ctx, next, snapshots(), "executor", "executor"); e != nil {
					t.Fatal("unsentlocknotreleased", e)
				}
			}
		})
	}
}
func TestCancellationCannotBeOverwrittenByLateSuccess(t *testing.T) {
	r := fixture(t)
	ctx := context.Background()
	c := approved(t, r)
	a, e := r.Claim(ctx, c, snapshots(), "executor", "executor")
	if e != nil {
		t.Fatal(e)
	}
	if e = r.StartAttempt(ctx, a[0].ID); e != nil {
		t.Fatal(e)
	}
	v, e := r.Get(ctx, c.ID)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.RequestCancel(ctx, v, "executor", "executor"); e != nil {
		t.Fatal(e)
	}
	if e = r.FinishAttempt(ctx, a[0].ID, true, nil); e == nil {
		t.Fatal("latesuccess")
	}
	list, e := r.Attempts(ctx, c.ID)
	if e != nil {
		t.Fatal(e)
	}
	if list[0].State != "outcome_unknown" {
		t.Fatal(list)
	}
}
func TestUnrecordedRunningAttemptBecomesUnknownAndReconciles(t *testing.T) {
	r := fixture(t)
	ctx := context.Background()
	c := approved(t, r)
	a, e := r.Claim(ctx, c, snapshots(), "executor", "executor")
	if e != nil {
		t.Fatal(e)
	}
	if e = r.StartAttempt(ctx, a[0].ID); e != nil {
		t.Fatal(e)
	}
	v, e := r.Finish(ctx, c.ID, "executor", "executor")
	if e != nil || v.Status != "outcome_unknown" {
		t.Fatal(v, e)
	}
	list, e := r.Attempts(ctx, c.ID)
	if e != nil {
		t.Fatal(e)
	}
	if list[0].State != "outcome_unknown" {
		t.Fatal(list)
	}
	v, e = r.Reconcile(ctx, v, a[0].ID, "succeeded", "Inspected schema: column present", "executor", "executor")
	if e != nil || v.Status != "succeeded" {
		t.Fatal(v, e)
	}
}
func TestPartialRolloutStopsUnstartedTarget(t *testing.T) {
	r := fixture(t)
	ctx := context.Background()
	i := input()
	i.Targets = append(i.Targets, Target{ConnectionID: "other", Node: "db:shop"})
	snap := snapshots()
	second := snap[0]
	second.Target.ConnectionID = "other"
	snap = append(snap, second)
	c, e := r.Create(ctx, i, "author", "author")
	if e != nil {
		t.Fatal(e)
	}
	c, e = r.Validate(ctx, c, "executor", snap, "author", "author")
	if e != nil {
		t.Fatal(e)
	}
	c, e = r.Transition(ctx, c, "awaiting_review", "author", "author", "")
	if e != nil {
		t.Fatal(e)
	}
	c, e = r.Transition(ctx, c, "approved", "reviewer", "reviewer", "")
	if e != nil {
		t.Fatal(e)
	}
	a, e := r.Claim(ctx, c, snap, "executor", "executor")
	if e != nil {
		t.Fatal(e)
	}
	if e = r.StartAttempt(ctx, a[0].ID); e != nil {
		t.Fatal(e)
	}
	if e = r.FinishAttempt(ctx, a[0].ID, true, nil); e != nil {
		t.Fatal(e)
	}
	v, e := r.Finish(ctx, c.ID, "executor", "executor")
	if e != nil || v.Status != "partially_applied" {
		t.Fatal(v, e)
	}
	a, e = r.Attempts(ctx, c.ID)
	if e != nil || a[0].State != "succeeded" || a[1].State != "cancelled" {
		t.Fatal(a, e)
	}
	if e = r.StartAttempt(ctx, a[1].ID); e == nil {
		t.Fatal("replayedsecond")
	}
}
func TestCancellationBeforeSendIsTerminalAfterRestart(t *testing.T) {
	r := fixture(t)
	ctx := context.Background()
	c := approved(t, r)
	if _, e := r.Claim(ctx, c, snapshots(), "executor", "executor"); e != nil {
		t.Fatal(e)
	}
	running, e := r.Get(ctx, c.ID)
	if e != nil {
		t.Fatal(e)
	}
	if _, e := r.RequestCancel(ctx, running, "executor", "executor"); e != nil {
		t.Fatal(e)
	}
	if _, e := r.RecoverInterrupted(ctx); e != nil {
		t.Fatal(e)
	}
	v, e := r.Get(ctx, c.ID)
	if e != nil || v.Status != "cancelled" {
		t.Fatal(v, e)
	}
}
func TestUnknownTargetCanReconcilePartiallyApplied(t *testing.T) {
	r := fixture(t)
	ctx := context.Background()
	c := approved(t, r)
	a, e := r.Claim(ctx, c, snapshots(), "executor", "executor")
	if e != nil {
		t.Fatal(e)
	}
	if e = r.StartAttempt(ctx, a[0].ID); e != nil {
		t.Fatal(e)
	}
	if e = r.FinishAttempt(ctx, a[0].ID, false, nil); e != nil {
		t.Fatal(e)
	}
	u, e := r.Finish(ctx, c.ID, "executor", "executor")
	if e != nil {
		t.Fatal(e)
	}
	p, e := r.Reconcile(ctx, u, a[0].ID, "partially_applied", "First DDL committed; second column absent", "executor", "executor")
	if e != nil || p.Status != "partially_applied" {
		t.Fatal(p, e)
	}
}
func TestRecoveryReclassifiesUnknownWithoutUnknownAttempt(t *testing.T) {
	r := fixture(t)
	ctx := context.Background()
	c := approved(t, r)
	a, e := r.Claim(ctx, c, snapshots(), "executor", "executor")
	if e != nil {
		t.Fatal(e)
	}
	if e = r.StartAttempt(ctx, a[0].ID); e != nil {
		t.Fatal(e)
	}
	if e = r.FinishAttempt(ctx, a[0].ID, false, nil); e != nil {
		t.Fatal(e)
	}
	u, e := r.Finish(ctx, c.ID, "executor", "executor")
	if e != nil || u.Status != "outcome_unknown" {
		t.Fatal(u, e)
	}
	if _, e = r.pool.Writer.Exec(`UPDATE database_change_attempts SET state='failed' WHERE id=?`, a[0].ID); e != nil {
		t.Fatal(e)
	}
	before, e := r.Get(ctx, c.ID)
	if e != nil || before.Status != "outcome_unknown" {
		t.Fatal(before, e)
	}
	n, e := r.RecoverInterrupted(ctx)
	if e != nil || n != 1 {
		t.Fatal(n, e)
	}
	u, e = r.Get(ctx, c.ID)
	if e != nil || u.Status != "failed" {
		t.Fatal(u, e)
	}
	n, e = r.RecoverInterrupted(ctx)
	if e != nil || n != 0 {
		t.Fatal(n, e)
	}
}
func TestArtifactHashPreservesFullDaemonSerdeMapOrder(t *testing.T) {
	c := Change{Revision: 1, Script: input().Script}
	got, e := ArtifactHash(c, "executor", snapshots())
	if e != nil || got != "1f2f7ac1059b6c1383ed95e50a26f86402aae4385367e13e1761cee99afa05cf" {
		t.Fatal(got, e)
	}
}
func TestStoredTargetsRejectNullAndMissingRequiredFields(t *testing.T) {
	r := fixture(t)
	ctx := context.Background()
	c, e := r.Create(ctx, input(), "a", "a")
	if e != nil {
		t.Fatal(e)
	}
	for _, raw := range []string{`null`, `[{"connection_id":"x"}]`, `[{"connection_id":null,"node":"db:x"}]`} {
		if _, e = r.pool.Writer.Exec(`UPDATE database_changes SET targets_json=? WHERE id=?`, raw, c.ID); e != nil {
			t.Fatal(e)
		}
		if _, e = r.Get(ctx, c.ID); e == nil {
			t.Fatal("corruptstoredtargets", raw)
		}
	}
}

func TestStoredValuesPreserveSourceNumberAndDuplicateMapSemantics(t *testing.T) {
	r := fixture(t)
	ctx := context.Background()
	c, e := r.Create(ctx, input(), "a", "a")
	if e != nil {
		t.Fatal(e)
	}
	raw := `{"z":1.00,"a":9007199254740993,"z":2.00}`
	want := `{"z":2.0,"a":9007199254740993}`
	if _, e = r.pool.Writer.Exec(`UPDATE database_changes SET validation_json=? WHERE id=?`, raw, c.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = r.pool.Writer.Exec(`UPDATE database_change_events SET data_json=? WHERE change_id=?`, raw, c.ID); e != nil {
		t.Fatal(e)
	}
	c, e = r.Get(ctx, c.ID)
	if e != nil || string(c.Validation) != want {
		t.Fatal(string(c.Validation), e)
	}
	h, e := r.History(ctx, c.ID)
	if e != nil || len(h) != 1 || string(h[0].Data) != want {
		t.Fatal(h, e)
	}
}
