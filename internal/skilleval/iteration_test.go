package skilleval

import (
	"context"
	"otto/internal/orderedjson"
	"otto/internal/proof"
	"otto/internal/skillmodel"
	"strings"
	"testing"
)

func TestIterationRatingPreservesExplicitZeroWeightsAndPublishesRealApproval(t *testing.T) {
	r, u, ws := evalRuntimeFixture(t)
	ctx := context.Background()
	v, e := r.o.Evals.CreateEvalEx(ctx, ws.ID, "skill", "task", "fixture", 1, nil, "score_only", nil, nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	it, e := r.o.Evals.AddIteration(ctx, v.ID, 1, nil, "skill", "body", "fixture", nil)
	if e != nil {
		t.Fatal(e)
	}
	score := skillmodel.EvalScore{Weights: skillmodel.ScoreWeights{Tests: 1}, Tests: skillmodel.SignalScore{Ran: true, Score: 37}, ProofStatus: "passed"}
	if e = r.o.Evals.SetIterScoring(ctx, it.ID, score, nil); e != nil {
		t.Fatal(e)
	}
	got, e := r.Rate(ctx, u, v.ID, it.ID, skillmodel.RateIterationReq{Rating: 9, Note: "real rating"})
	if e != nil {
		t.Fatal(e)
	}
	stored := got.Iterations[0]
	if stored.Scoring == nil || stored.Scoring.Human.Rating == nil || *stored.Scoring.Human.Rating != 5 || stored.Scoring.Composite != 37 || stored.Scoring.Weights.Human != 0 || stored.Score != 37 {
		t.Fatal(stored)
	}
	if stored.ProofPackID == nil {
		t.Fatal("missing real Proof")
	}
	arts, e := r.o.Proof.Repository().ListArtifacts(ctx, *stored.ProofPackID)
	if e != nil || len(arts) != 1 || arts[0].Kind != proof.ArtifactApproval {
		t.Fatal(arts, e)
	}
	// GET score is a stored snapshot; it must never rerun commands.
	snapshot, e := r.IterationScore(ctx, u, v.ID, it.ID)
	if e != nil || snapshot.Composite != 37 {
		t.Fatal(snapshot, e)
	}
}
func TestIterationSnapshotsMissingProofAndSourceDiffFallback(t *testing.T) {
	r, u, ws := evalRuntimeFixture(t)
	ctx := context.Background()
	v, e := r.o.Evals.CreateEval(ctx, ws.ID, "skill", "task", "fixture", 1, nil)
	if e != nil {
		t.Fatal(e)
	}
	it, e := r.o.Evals.AddIteration(ctx, v.ID, 1, nil, "skill", "body", "fixture", nil)
	if e != nil {
		t.Fatal(e)
	}
	score, e := r.IterationScore(ctx, u, v.ID, it.ID)
	if e != nil || score.Weights != skillmodel.DefaultScoreWeights() {
		t.Fatal(score, e)
	}
	value, e := r.IterationProof(ctx, u, v.ID, it.ID)
	if e != nil {
		t.Fatal(e)
	}
	raw, _ := orderedjson.Marshal(value)
	if string(raw) != `{"exists":false}` {
		t.Fatal(string(raw))
	}
	diff, e := r.ImplDiff(ctx, u, v.ID, it.ID)
	if e != nil || diff.Diff != "" || diff.Truncated {
		t.Fatal(diff, e)
	}
	path := t.TempDir() + "/gone"
	if e = r.o.Evals.SetIterImpl(ctx, it.ID, nil, "", &path); e != nil {
		t.Fatal(e)
	}
	diff, e = r.ImplDiff(ctx, u, v.ID, it.ID)
	if e != nil || diff.Diff != "(worktree no longer available)" || diff.Truncated {
		t.Fatal(diff, e)
	}
}
func TestIterationRegressionCapturesCommandsAndDeduplicatesOriginalTask(t *testing.T) {
	r, u, ws := evalRuntimeFixture(t)
	ctx := context.Background()
	cfg, e := skillmodel.ToValue(skillmodel.StartSkillEvalReq{Source: skillmodel.SkillSourceReq{Kind: "library", Reference: "skill"}, Task: "task", ImplCLI: "fixture", Iterations: 1, ValidatorPasses: 1, Mode: "generate", TestCmd: evalString(" explicit test "), LintCmd: evalString("lint")})
	if e != nil {
		t.Fatal(e)
	}
	v, e := r.o.Evals.CreateEval(ctx, ws.ID, "skill", "task", "fixture", 1, cfg)
	if e != nil {
		t.Fatal(e)
	}
	it, e := r.o.Evals.AddIteration(ctx, v.ID, 1, nil, "skill", "body", "fixture", nil)
	if e != nil {
		t.Fatal(e)
	}
	g, e := r.Regression(ctx, u, v.ID, it.ID, skillmodel.RegressionReq{})
	if e != nil {
		t.Fatal(e)
	}
	if g.RepoKey != ws.ID || g.Name != "regression: skill" || g.TestCmd != " explicit test " || g.LintCmd != "lint" || g.Origin != "regression" || !g.Enabled || !strings.Contains(g.Rubric, "iter 1 (proof was '')") {
		t.Fatal(g)
	}
	name := "ignored"
	again, e := r.Regression(ctx, u, v.ID, it.ID, skillmodel.RegressionReq{Name: &name})
	if e != nil || again.ID != g.ID || again.Name != g.Name {
		t.Fatal(again, e)
	}
}
func evalString(s string) *string { return &s }
