package skilleval

import (
	"context"
	"errors"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/skillmodel"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSourceCancellationStorageFailureIsReportedWithoutSignallingWorker(t *testing.T) {
	r, u, v, _ := ratingFixture(t)
	ctx := context.Background()
	if e := r.o.Evals.SetStatus(ctx, v.ID, skillmodel.EvalRunning, nil); e != nil {
		t.Fatal(e)
	}
	lease, ok := r.registry.Claim(v.ID + ":retry:validation")
	if !ok {
		t.Fatal("lease")
	}
	defer lease.Release()
	if _, e := r.o.Store.Writer.ExecContext(ctx, `CREATE TRIGGER reject_cancel BEFORE UPDATE OF status ON skill_evals WHEN NEW.status='cancelled' BEGIN SELECT RAISE(ABORT,'cancel unavailable'); END`); e != nil {
		t.Fatal(e)
	}
	if _, e := r.Cancel(ctx, u, v.ID); e == nil {
		t.Fatal("cancel returned false success")
	}
	saved, e := r.o.Evals.GetEval(ctx, v.ID)
	if e != nil || saved.Status != skillmodel.EvalRunning || lease.Flag().Load() {
		t.Fatal(saved, e, lease.Flag().Load())
	}
	if _, e = r.o.Store.Writer.ExecContext(ctx, `DROP TRIGGER reject_cancel`); e != nil {
		t.Fatal(e)
	}
	saved, e = r.Cancel(ctx, u, v.ID)
	if e != nil || saved.Status != skillmodel.EvalCancelled || !lease.Flag().Load() {
		t.Fatal(saved, e, lease.Flag().Load())
	}
}
func TestSourcePromotionWaiverFailurePreservesLibraryAndCanRetry(t *testing.T) {
	r, u, v, it := ratingFixture(t)
	ctx := context.Background()
	u.IsRoot = true
	a := auth.Context{RealUser: u, EffectiveUser: u}
	name := "promotion-waiver-fixture"
	if e := r.o.Library.PutSkill(name, "previous body"); e != nil {
		t.Fatal(e)
	}
	cfg := r.loadConfig(ctx)
	cfg.PromoteMinScore = 100
	cfg.RequireProofPass = true
	if e := r.SetConfig(ctx, cfg); e != nil {
		t.Fatal(e)
	}
	if _, e := r.o.Store.Writer.ExecContext(ctx, `CREATE TRIGGER reject_waiver BEFORE UPDATE OF waived_by ON proof_packs BEGIN SELECT RAISE(ABORT,'waiver unavailable'); END`); e != nil {
		t.Fatal(e)
	}
	q := skillmodel.PromoteSkillReq{IterationID: it.ID, Source: "tested", Name: name, Force: true}
	if _, e := r.Promote(ctx, a, v.ID, q); e == nil {
		t.Fatal("waiver failed but promoted")
	}
	saved, e := r.o.Evals.GetEval(ctx, v.ID)
	if e != nil || saved.Promoted || r.o.Library.GetSkill(name).Body != "previous body" {
		t.Fatal(saved, e)
	}
	packID := *saved.Iterations[0].ProofPackID
	p, e := r.o.Proof.Repository().GetPack(ctx, packID)
	if e != nil || p.WaivedBy != nil {
		t.Fatal(p, e)
	}
	if _, e = r.o.Store.Writer.ExecContext(ctx, `DROP TRIGGER reject_waiver`); e != nil {
		t.Fatal(e)
	}
	got, e := r.Promote(ctx, a, v.ID, q)
	if e != nil || got.Body != it.SkillBefore {
		t.Fatal(got, e)
	}
	saved, e = r.o.Evals.GetEval(ctx, v.ID)
	if e != nil || !saved.Promoted {
		t.Fatal(saved, e)
	}
	p, e = r.o.Proof.Repository().GetPack(ctx, packID)
	if e != nil || p.WaivedBy == nil || *p.WaivedBy != u.ID {
		t.Fatal(p, e)
	}
}
func TestSourcePromotionDoesNotReportSuccessWhenMetadataRowDisappears(t *testing.T) {
	r, u, v, it := ratingFixture(t)
	ctx := context.Background()
	u.IsRoot = true
	if _, e := r.o.Store.Writer.ExecContext(ctx, `CREATE TRIGGER remove_promoted BEFORE UPDATE OF promoted ON skill_evals BEGIN DELETE FROM skill_evals WHERE id=OLD.id; SELECT RAISE(IGNORE); END`); e != nil {
		t.Fatal(e)
	}
	q := skillmodel.PromoteSkillReq{IterationID: it.ID, Source: "tested", Name: "promotion-deleted-fixture", Force: true}
	_, e := r.Promote(ctx, auth.Context{RealUser: u, EffectiveUser: u}, v.ID, q)
	if e == nil || !strings.Contains(e.Error(), "written") || !strings.Contains(e.Error(), "no longer exists") || strings.Contains(e.Error(), "retry") {
		t.Fatal(e)
	}
	if got := r.o.Library.GetSkill(q.Name); got == nil || got.Body != it.SkillBefore {
		t.Fatal(got)
	}
	_, e = r.o.Evals.GetEval(ctx, v.ID)
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.NotFound {
		t.Fatal(e)
	}
}
func TestSourceForcedPromotionRequiresRootHumanBeforeAnyLibraryWrite(t *testing.T) {
	r, u, v, it := ratingFixture(t)
	ctx := context.Background()
	q := skillmodel.PromoteSkillReq{IterationID: it.ID, Source: "tested", Name: "promotion-auth-fixture", Force: true}
	a := auth.Context{RealUser: u, EffectiveUser: u}
	_, e := r.Promote(ctx, a, v.ID, q)
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.Forbidden {
		t.Fatal(e)
	}
	u.IsRoot = true
	a.RealUser = u
	a.EffectiveUser = u
	sid := "fixture-agent"
	a.ManagedSessionID = &sid
	_, e = r.Promote(ctx, a, v.ID, q)
	if !errors.As(e, &ce) || ce.Kind != core.Forbidden {
		t.Fatal(e)
	}
	if r.o.Library.GetSkill(q.Name) != nil {
		t.Fatal("unauthorized library write")
	}
	saved, e := r.o.Evals.GetEval(ctx, v.ID)
	if e != nil || saved.Promoted {
		t.Fatal(saved, e)
	}
}
func TestSourceRetryAdmissionCancellationAndCleanupKeepAttemptIdentity(t *testing.T) {
	r, _, _ := evalRuntimeFixture(t)
	id := "eval:retry:iteration:0"
	first, ok := r.registry.Claim(id)
	if !ok {
		t.Fatal("firstclaim")
	}
	if _, ok = r.registry.Claim(id); ok {
		t.Fatal("duplicateclaim")
	}
	other, ok := r.registry.Claim("other:retry:iteration:0")
	if !ok {
		t.Fatal("other claim")
	}
	r.registry.SignalPrefix("eval:retry:")
	if !first.Flag().Load() || other.Flag().Load() {
		t.Fatal("signal")
	}
	other.Release()
	if r.registry.IsLive("other:retry:iteration:0") {
		t.Fatal("other lease leaked")
	}
	replacement := &atomic.Bool{}
	r.registry.WithFlags(func(m map[string]*atomic.Bool) { m[id] = replacement })
	first.Release()
	if r.registry.Flag(id) != replacement {
		t.Fatal("stale release cleared replacement")
	}
	r.registry.WithFlags(func(m map[string]*atomic.Bool) { delete(m, id) })
	next, ok := r.registry.Claim(id)
	if !ok {
		t.Fatal("retryclaim")
	}
	next.Release()
	if r.registry.IsLive(id) {
		t.Fatal("lease leaked")
	}
}
func TestSourceSkillEvalAttemptPathsAreUnique(t *testing.T) {
	a := outputPath("/private", "eval", 1, "val0")
	b := outputPath("/private", "eval", 1, "val0")
	if a == b {
		t.Fatal(a, b)
	}
}
func TestSourceHumanRatingPreservesExplicitZeroSignalWeights(t *testing.T) {
	r, u, v, it := ratingFixture(t)
	ctx := context.Background()
	current, e := r.o.Evals.GetIteration(ctx, it.ID)
	if e != nil {
		t.Fatal(e)
	}
	score := *current.Scoring
	score.Weights = skillmodel.ScoreWeights{Lint: 1}
	score.Composite = 100
	if e = r.o.Evals.PublishIterScoring(ctx, v.ID, it.ID, score, *current.ProofPackID, nil, "custom weights"); e != nil {
		t.Fatal(e)
	}
	rated, e := r.Rate(ctx, u, v.ID, it.ID, skillmodel.RateIterationReq{Rating: 1, Note: "record feedback without changing the scoring policy"})
	if e != nil {
		t.Fatal(e)
	}
	scored := rated.Iterations[0].Scoring
	if scored.Human.Rating == nil || *scored.Human.Rating != 1 || scored.Weights != score.Weights || scored.Composite != 100 || rated.BestScore == nil || *rated.BestScore != 100 || rated.CompositeScore == nil || *rated.CompositeScore != 100 {
		t.Fatal(rated)
	}
	assertRatingCommands(t, *scored)
}
