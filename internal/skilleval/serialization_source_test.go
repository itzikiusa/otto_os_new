package skilleval

import (
	"context"
	"errors"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/skillevalscore"
	"otto/internal/skillmodel"
	"testing"
	"time"
)

func TestSourcePromotionWaitsForPublicationAndRechecksPendingScore(t *testing.T) {
	r, u, v, it := ratingFixture(t)
	ctx := context.Background()
	u.IsRoot = true
	unlock, e := skillevalscore.UpdateGuard(ctx, v.ID)
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		if unlock != nil {
			unlock()
		}
	}()
	done := make(chan error, 1)
	started := make(chan struct{})
	go func() {
		close(started)
		_, e := r.Promote(ctx, auth.Context{RealUser: u, EffectiveUser: u}, v.ID, skillmodel.PromoteSkillReq{IterationID: it.ID, Source: "tested", Name: "interrupted-promotion-fixture"})
		done <- e
	}()
	<-started
	select {
	case e := <-done:
		t.Fatal("promotion escaped publication lock", e)
	case <-time.After(100 * time.Millisecond):
	}
	if r.o.Library.GetSkill("interrupted-promotion-fixture") != nil {
		t.Fatal("library changed before publication")
	}
	current, e := r.o.Evals.GetIteration(ctx, it.ID)
	if e != nil {
		t.Fatal(e)
	}
	pending := *current.Scoring
	pending.ProofStatus = "pending"
	pending.DoneScore = 0
	if e = r.o.Evals.BeginHumanRating(ctx, v.ID, it.ID, pending); e != nil {
		t.Fatal(e)
	}
	unlock()
	unlock = nil
	select {
	case e = <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("promotion did not resume")
	}
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.Conflict {
		t.Fatal(e)
	}
	if r.o.Library.GetSkill("interrupted-promotion-fixture") != nil {
		t.Fatal("stale score was promoted")
	}
}
func TestSourceRatingReselectsBestIterationFromCurrentScores(t *testing.T) {
	r, u, ws := evalRuntimeFixture(t)
	ctx := context.Background()
	v, e := r.o.Evals.CreateEval(ctx, ws.ID, "skill", "task", "fixture", 2, nil)
	if e != nil {
		t.Fatal(e)
	}
	var first string
	for _, n := range []uint32{1, 2} {
		it, e := r.o.Evals.AddIteration(ctx, v.ID, n, nil, "skill", "body", "fixture", nil)
		if e != nil {
			t.Fatal(e)
		}
		if n == 1 {
			first = it.ID
		}
		rating := uint8(6 - n)
		if _, e = r.Rate(ctx, u, v.ID, it.ID, skillmodel.RateIterationReq{Rating: rating, Note: "initial"}); e != nil {
			t.Fatal(e)
		}
	}
	initial, e := r.o.Evals.GetEval(ctx, v.ID)
	if e != nil || initial.BestIteration == nil || *initial.BestIteration != 1 || initial.BestScore == nil || *initial.BestScore != 100 {
		t.Fatal(initial, e)
	}
	stored, e := r.Rate(ctx, u, v.ID, first, skillmodel.RateIterationReq{Rating: 1, Note: "corrected"})
	if e != nil || stored.BestIteration == nil || *stored.BestIteration != 2 || stored.BestScore == nil || *stored.BestScore != 80 || stored.CompositeScore == nil || *stored.CompositeScore != 80 {
		t.Fatal(stored, e)
	}
}
func TestSourceLateStopKeepsFinishedEvaluation(t *testing.T) {
	r, _, v, _ := ratingFixture(t)
	ctx := context.Background()
	if e := r.CancelRun(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	saved, e := r.o.Evals.GetEval(ctx, v.ID)
	if e != nil || saved.Status != skillmodel.EvalDone {
		t.Fatal(saved, e)
	}
}
