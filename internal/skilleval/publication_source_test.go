package skilleval

import (
	"context"
	"errors"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/skillmodel"
	"strings"
	"testing"
)

func TestSourceRatingStorageFailureDoesNotKeepStalePublishableScore(t *testing.T) {
	r, u, v, it := ratingFixture(t)
	ctx := context.Background()
	for _, trigger := range []string{`CREATE TRIGGER reject_publication BEFORE UPDATE OF scoring_json ON skill_eval_iterations WHEN json_extract(NEW.scoring_json,'$.proof_status')!='pending' BEGIN SELECT RAISE(ABORT,'injected scoring failure'); END`, `CREATE TRIGGER reject_publication BEFORE UPDATE OF composite_score ON skill_evals WHEN NEW.composite_score IS NOT NULL BEGIN SELECT RAISE(ABORT,'injected headline failure'); END`, `CREATE TRIGGER reject_publication BEFORE UPDATE ON proof_artifacts WHEN NEW.kind='approval' BEGIN SELECT RAISE(ABORT,'injected approval failure'); END`, `CREATE TRIGGER reject_publication BEFORE UPDATE ON proof_packs BEGIN SELECT RAISE(ABORT,'injected proof status failure'); END`} {
		if _, e := r.o.Store.Writer.ExecContext(ctx, trigger); e != nil {
			t.Fatal(e)
		}
		if _, e := r.Rate(ctx, u, v.ID, it.ID, skillmodel.RateIterationReq{Rating: 1, Note: "new"}); e == nil {
			t.Fatal("rating falsely succeeded", trigger)
		}
		saved, e := r.o.Evals.GetEval(ctx, v.ID)
		if e != nil {
			t.Fatal(e)
		}
		pending := saved.Iterations[0].Scoring
		if saved.Iterations[0].HumanRating == nil || *saved.Iterations[0].HumanRating != 1 || pending.ProofStatus != "pending" || pending.Human.Rating == nil || *pending.Human.Rating != 1 || saved.BestScore != nil || saved.BestIteration != nil || saved.CompositeScore != nil {
			t.Fatal(saved)
		}
		assertRatingCommands(t, *pending)
		gate := r.iterationGate(ctx, saved, saved.Iterations[0])
		if gate.Allowed || gate.RequireProof {
			t.Fatal(gate)
		}
		if _, e = r.o.Store.Writer.ExecContext(ctx, `DROP TRIGGER reject_publication`); e != nil {
			t.Fatal(e)
		}
		recovered, e := r.Rate(ctx, u, v.ID, it.ID, skillmodel.RateIterationReq{Rating: 1, Note: "recovered"})
		if e != nil {
			t.Fatal(e)
		}
		score := recovered.Iterations[0].Scoring
		assertRatingCommands(t, *score)
		if score.ProofStatus == "pending" || score.Human.Note != "recovered" || recovered.BestScore == nil || *recovered.BestScore != score.Composite || recovered.CompositeScore == nil || *recovered.CompositeScore != score.Composite || !r.iterationGate(ctx, recovered, recovered.Iterations[0]).Allowed {
			t.Fatal(recovered)
		}
	}
}
func TestSourcePromotionMetadataFailureReportsWrittenSkillAndCanRetry(t *testing.T) {
	r, u, v, it := ratingFixture(t)
	ctx := context.Background()
	u.IsRoot = true
	a := auth.Context{RealUser: u, EffectiveUser: u}
	name := "promotion-metadata-fixture"
	if e := r.o.Library.PutSkill(name, "previous body"); e != nil {
		t.Fatal(e)
	}
	if r.o.Library.GetSkill(name).Body != "previous body" {
		t.Fatal("old body")
	}
	if _, e := r.o.Store.Writer.ExecContext(ctx, `CREATE TRIGGER reject_promoted BEFORE UPDATE OF promoted ON skill_evals BEGIN SELECT RAISE(ABORT,'promotion metadata unavailable'); END`); e != nil {
		t.Fatal(e)
	}
	q := skillmodel.PromoteSkillReq{IterationID: it.ID, Source: "tested", Name: name}
	_, e := r.Promote(ctx, a, v.ID, q)
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.Internal {
		t.Fatal(e)
	}
	if e == nil || !strings.Contains(e.Error(), name) || !strings.Contains(e.Error(), "written") || !strings.Contains(e.Error(), "retry") {
		t.Fatal(e)
	}
	if got := r.o.Library.GetSkill(name); got == nil || got.Body != it.SkillBefore {
		t.Fatal(got)
	}
	saved, e := r.o.Evals.GetEval(ctx, v.ID)
	if e != nil || saved.Promoted || saved.PromotedAt != nil || saved.PromotedBy != nil {
		t.Fatal(saved, e)
	}
	if _, e = r.o.Store.Writer.ExecContext(ctx, `DROP TRIGGER reject_promoted`); e != nil {
		t.Fatal(e)
	}
	got, e := r.Promote(ctx, a, v.ID, q)
	if e != nil || got.Body != it.SkillBefore {
		t.Fatal(got, e)
	}
	saved, e = r.o.Evals.GetEval(ctx, v.ID)
	if e != nil || !saved.Promoted || saved.PromotedAt == nil || saved.PromotedBy == nil || *saved.PromotedBy != u.ID {
		t.Fatal(saved, e)
	}
}
