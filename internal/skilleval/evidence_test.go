package skilleval

import (
	"context"
	"otto/internal/proof"
	"otto/internal/skillevalcore"
	"otto/internal/skillmodel"
	"testing"
)

func TestSourceMalformedValidationCannotPublishPassedReviewEvidence(t *testing.T) {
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
	pack, e := r.o.Proof.Gate(ctx, proof.WorkItemTask, it.ID, ws.ID, "fixture", u.ID)
	if e != nil {
		t.Fatal(e)
	}
	it.ProofPackID = &pack.ID
	for _, c := range []struct {
		texts  []string
		status string
		score  float64
	}{{[]string{"[]"}, "done", 100}, {[]string{"not json"}, "error", 0}, {[]string{`[{"issue":`}, "error", 0}, {[]string{"[{}]"}, "error", 0}, {[]string{"[]", "not json"}, "error", 0}, {[]string{"not json", "[]"}, "error", 0}, {[]string{"[]", "[]"}, "done", 100}} {
		scores := []float64{}
		findings := []skillmodel.EvalFinding{}
		for _, text := range c.texts {
			skillevalcore.RecordValidationPass(skillevalcore.AgentOutcome{Text: text}, &scores, &findings)
		}
		base := skillmodel.EvalValidationState{Validation: "fixture", Name: "fixture", Provider: "fixture", Status: "running", Findings: []skillmodel.EvalFinding{}}
		state := skillevalcore.FinishValidation(base, nil, scores, findings, uint32(len(c.texts)))
		if state.Status != c.status {
			t.Fatal(c.texts, state.Status, c.status)
		}
		if state.Score != c.score {
			t.Fatal(c.texts, state.Score, c.score)
		}
		clean := state
		clean.Status = "done"
		clean.Score = 100
		clean.Passed = true
		if e = r.o.Evals.SetIterAgents(ctx, it.ID, []skillmodel.EvalValidationState{state, clean}); e != nil {
			t.Fatal(e)
		}
		stored, e := r.o.Evals.GetIteration(ctx, it.ID)
		if e != nil {
			t.Fatal(e)
		}
		stored.ProofPackID = &pack.ID
		score, _, e := r.o.Scoring.RescoreValidation(ctx, v, stored, nil)
		if e != nil {
			t.Fatal(e)
		}
		if score.Review.Score != c.score {
			t.Fatal(c.texts, score.Review.Score, c.score)
		}
		artifacts, e := r.o.Proof.Repository().ListArtifactsMeta(ctx, pack.ID)
		if e != nil {
			t.Fatal(e)
		}
		found := false
		for _, a := range artifacts {
			if a.Kind == proof.ArtifactReview {
				found = true
				want := proof.ArtifactFailed
				if c.status == "done" {
					want = proof.ArtifactPassed
				}
				if a.Status != want {
					t.Fatal(c.texts, a.Status, want)
				}
			}
		}
		if !found {
			t.Fatal("missing real Review proof artifact")
		}
		if e = r.o.Evals.SetIterScoring(ctx, it.ID, score, &pack.ID); e != nil {
			t.Fatal(e)
		}
		if e = r.o.Evals.SetIterScore(ctx, it.ID, 100); e != nil {
			t.Fatal(e)
		}
		if e = r.o.Scoring.PublishValidationRetry(ctx, v.ID, it.ID, &score); e != nil {
			t.Fatal(e)
		}
		published, e := r.o.Evals.GetIteration(ctx, it.ID)
		if e != nil {
			t.Fatal(e)
		}
		if published.Score != (100+c.score)/2 {
			t.Fatal(c.texts, published.Score)
		}
		if published.Scoring == nil || published.Scoring.Review.Score != c.score {
			t.Fatal(c.texts, published.Scoring)
		}
	}
}
