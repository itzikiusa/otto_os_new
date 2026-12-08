package skilleval

import (
	"context"
	"errors"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"otto/internal/skillmodel"
	"otto/internal/skillscore"
	"testing"
)

func ratingFixture(t *testing.T) (*Runtime, identity.User, skillmodel.SkillEval, skillmodel.EvalIteration) {
	t.Helper()
	r, u, ws := evalRuntimeFixture(t)
	ctx := context.Background()
	v, e := r.o.Evals.CreateEval(ctx, ws.ID, "skill", "task", "fixture", 1, orderedjson.New())
	if e != nil {
		t.Fatal(e)
	}
	it, e := r.o.Evals.AddIteration(ctx, v.ID, 1, nil, "skill", "body", "fixture", []skillmodel.EvalValidationState{{Validation: "correctness", Name: "fixture", Provider: "fixture", Status: "done", Passed: true, Score: 100, Findings: []skillmodel.EvalFinding{}}})
	if e != nil {
		t.Fatal(e)
	}
	rated, e := r.Rate(ctx, u, v.ID, it.ID, skillmodel.RateIterationReq{Rating: 5, Note: "original"})
	if e != nil {
		t.Fatal(e)
	}
	score := *rated.Iterations[0].Scoring
	score.Tests = skillscore.SignalFromCmd(true, false, "original failed tests")
	score.Lint = skillscore.SignalFromCmd(true, true, "original passing lint")
	score.Composite = skillscore.ComputeComposite(&score)
	if e = r.o.Evals.PublishIterScoring(ctx, v.ID, it.ID, score, *rated.Iterations[0].ProofPackID, nil, "fixture"); e != nil {
		t.Fatal(e)
	}
	if e = r.o.Evals.SetStatus(ctx, v.ID, skillmodel.EvalDone, nil); e != nil {
		t.Fatal(e)
	}
	if e = r.o.Evals.SetIterStatus(ctx, it.ID, "done", "complete"); e != nil {
		t.Fatal(e)
	}
	cfg := r.loadConfig(ctx)
	cfg.RequireProofPass = false
	cfg.PromoteMinScore = 0
	if e = r.SetConfig(ctx, cfg); e != nil {
		t.Fatal(e)
	}
	return r, u, v, it
}
func assertRatingCommands(t *testing.T, s skillmodel.EvalScore) {
	t.Helper()
	if !s.Tests.Ran || s.Tests.Score != 0 || s.Tests.Detail != "original failed tests" || !s.Lint.Ran || s.Lint.Score != 100 || s.Lint.Detail != "original passing lint" {
		t.Fatal(s)
	}
}
func TestSourceDroppedRatingHandlerRecoversPendingEvidenceAndApproval(t *testing.T) {
	r, u, v, it := ratingFixture(t)
	ready := make(chan struct{})
	r.afterRatingPending = func(ctx context.Context, _ string) error { close(ready); <-ctx.Done(); return ctx.Err() }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, e := r.Rate(ctx, u, v.ID, it.ID, skillmodel.RateIterationReq{Rating: 1, Note: "interrupted"})
		done <- e
	}()
	<-ready
	cancel()
	if e := <-done; !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	saved, e := r.o.Evals.GetEval(context.Background(), v.ID)
	if e != nil {
		t.Fatal(e)
	}
	score := saved.Iterations[0].Scoring
	assertRatingCommands(t, *score)
	if score.ProofStatus != "pending" || score.Human.Rating == nil || *score.Human.Rating != 1 || saved.CompositeScore != nil || r.iterationGate(context.Background(), saved, saved.Iterations[0]).Allowed {
		t.Fatal(saved)
	}
	r.afterRatingPending = nil
	recovered, e := r.Rate(context.Background(), u, v.ID, it.ID, skillmodel.RateIterationReq{Rating: 1, Note: "recovered"})
	if e != nil {
		t.Fatal(e)
	}
	score = recovered.Iterations[0].Scoring
	assertRatingCommands(t, *score)
	if score.ProofStatus == "pending" || score.Human.Rating == nil || *score.Human.Rating != 1 || recovered.CompositeScore == nil || *recovered.CompositeScore != score.Composite || recovered.BestScore == nil || *recovered.BestScore != score.Composite {
		t.Fatal(recovered)
	}
	arts, e := r.o.Proof.Repository().ListArtifacts(context.Background(), *recovered.Iterations[0].ProofPackID)
	if e != nil {
		t.Fatal(e)
	}
	found := false
	for _, a := range arts {
		if a.Kind == "approval" {
			found = true
			o := a.Metadata.(*orderedjson.Object)
			n, _ := o.Get("rating")
			raw, _ := orderedjson.Marshal(n)
			if string(raw) != "1" {
				t.Fatal(n)
			}
		}
	}
	if !found {
		t.Fatal("approval absent")
	}
}
