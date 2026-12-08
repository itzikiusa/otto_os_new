package skilleval

import (
	"context"
	"fmt"
	"os"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"otto/internal/proof"
	"otto/internal/skillevalscore"
	"otto/internal/skillmodel"
	"otto/internal/skillscore"
	"strings"
)

func findIteration(v skillmodel.SkillEval, id string) (skillmodel.EvalIteration, error) {
	for _, it := range v.Iterations {
		if it.ID == id {
			return it, nil
		}
	}
	return skillmodel.EvalIteration{}, core.Error{Kind: core.NotFound, Detail: "iteration"}
}
func defaultIterationScore(it skillmodel.EvalIteration) skillmodel.EvalScore {
	if it.Scoring != nil {
		return *it.Scoring
	}
	return skillmodel.EvalScore{Weights: skillmodel.DefaultScoreWeights()}
}
func (r *Runtime) IterationScore(parent context.Context, user identity.User, id, itID string) (skillmodel.EvalScore, error) {
	ctx, done, e := r.admit(parent)
	if e != nil {
		return skillmodel.EvalScore{}, e
	}
	defer done()
	v, e := r.o.Evals.GetEval(ctx, id)
	if e != nil {
		return skillmodel.EvalScore{}, e
	}
	if e = r.o.Roles.Check(ctx, user, v.WorkspaceID, auth.Viewer); e != nil {
		return skillmodel.EvalScore{}, e
	}
	it, e := findIteration(v, itID)
	if e != nil {
		return skillmodel.EvalScore{}, e
	}
	return defaultIterationScore(it), nil
}
func (r *Runtime) IterationProof(parent context.Context, user identity.User, id, itID string) (*orderedjson.Object, error) {
	ctx, done, e := r.admit(parent)
	if e != nil {
		return nil, e
	}
	defer done()
	v, e := r.o.Evals.GetEval(ctx, id)
	if e != nil {
		return nil, e
	}
	if e = r.o.Roles.Check(ctx, user, v.WorkspaceID, auth.Viewer); e != nil {
		return nil, e
	}
	it, e := findIteration(v, itID)
	if e != nil {
		return nil, e
	}
	out := orderedjson.New()
	if it.ProofPackID == nil {
		out.Set("exists", false)
		return out, nil
	}
	p, e := r.o.Proof.Repository().GetPack(ctx, *it.ProofPackID)
	if e != nil {
		return nil, e
	}
	arts, e := r.o.Proof.Repository().ListArtifacts(ctx, p.ID)
	if e != nil {
		arts = []proof.Artifact{}
	}
	badges := []string{}
	for _, b := range proof.ComputeBadges(p, arts) {
		badges = append(badges, string(b))
	}
	contract := proof.ComputeDoneContract(p, arts, r.o.Proof.PolicyForPack(ctx, p))
	artifacts := []any{}
	for _, a := range arts {
		content := ""
		if a.ContentRef != nil {
			content = *a.ContentRef
		}
		preview, truncated := proof.Preview(content)
		item := orderedjson.New()
		item.Set("kind", string(a.Kind))
		item.Set("title", a.Title)
		item.Set("status", string(a.Status))
		item.Set("preview", preview)
		item.Set("truncated", truncated)
		item.Set("metadata", a.Metadata)
		artifacts = append(artifacts, item)
	}
	out.Set("exists", true)
	out.Set("id", p.ID)
	out.Set("status", string(p.Status))
	out.Set("risk_score", p.RiskScore)
	out.Set("done_score", p.DoneScore)
	out.Set("badges", badges)
	out.Set("contract", contract)
	out.Set("artifacts", artifacts)
	return out, nil
}
func (r *Runtime) Rate(parent context.Context, user identity.User, id, itID string, q skillmodel.RateIterationReq) (skillmodel.SkillEval, error) {
	ctx, done, e := r.admit(parent)
	if e != nil {
		return skillmodel.SkillEval{}, e
	}
	defer done()
	v, e := r.o.Evals.GetEval(ctx, id)
	if e != nil {
		return v, e
	}
	if e = r.o.Roles.Check(ctx, user, v.WorkspaceID, auth.Editor); e != nil {
		return v, e
	}
	unlock, e := skillevalscore.UpdateGuard(ctx, id)
	if e != nil {
		return v, e
	}
	defer unlock()
	v, e = r.o.Evals.GetEval(ctx, id)
	if e != nil {
		return v, e
	}
	it, e := findIteration(v, itID)
	if e != nil {
		return v, e
	}
	rating := min(q.Rating, 5)
	pending := defaultIterationScore(it)
	pending.Human = skillscore.HumanScore(&rating, q.Note, user.ID)
	pending.Composite = skillscore.ComputeComposite(&pending)
	pending.ProofStatus = "pending"
	pending.DoneScore = 0
	if e = r.o.Evals.BeginHumanRating(ctx, id, itID, pending); e != nil {
		return v, e
	}
	if r.afterRatingPending != nil {
		if e = r.afterRatingPending(ctx, itID); e != nil {
			return v, e
		}
	}
	score, pack, e := r.o.Scoring.RescoreWithHuman(ctx, v, it, rating, q.Note, user.ID)
	if e != nil {
		return v, e
	}
	var mean *float64
	if v.Mode == "score_only" {
		value := score.Composite
		mean = &value
	}
	if e = r.o.Evals.PublishIterScoring(ctx, id, itID, score, pack, mean, "Rating updated"); e != nil {
		return v, e
	}
	return r.o.Evals.GetEval(ctx, id)
}
func (r *Runtime) Regression(parent context.Context, user identity.User, id, itID string, q skillmodel.RegressionReq) (skillmodel.GoldenTask, error) {
	ctx, done, e := r.admit(parent)
	if e != nil {
		return skillmodel.GoldenTask{}, e
	}
	defer done()
	v, e := r.o.Evals.GetEval(ctx, id)
	if e != nil {
		return skillmodel.GoldenTask{}, e
	}
	if e = r.o.Roles.Check(ctx, user, v.WorkspaceID, auth.Editor); e != nil {
		return skillmodel.GoldenTask{}, e
	}
	it, e := findIteration(v, itID)
	if e != nil {
		return skillmodel.GoldenTask{}, e
	}
	if existing, e := r.o.Golden.FindBySourceIter(ctx, itID); e == nil && existing != nil {
		return *existing, nil
	}
	cfg, e := skillmodel.FromValue[skillmodel.StartSkillEvalReq](v.Config)
	if e != nil {
		cfg = skillmodel.StartSkillEvalReq{Task: v.Task, ImplCLI: v.ImplCLI, Iterations: 1, ValidatorPasses: 1, Mode: v.Mode, GoldenTaskID: v.GoldenTaskID}
	}
	golden, e := goldenForWorkspace(ctx, r.o.Golden, v.WorkspaceID, v.GoldenTaskID)
	if e != nil {
		return skillmodel.GoldenTask{}, e
	}
	conf := r.loadConfig(ctx)
	tests, lints := &conf.DefaultTestCmd, &conf.DefaultLintCmd
	if golden != nil {
		tests = firstNonempty(&golden.TestCmd, tests)
		lints = firstNonempty(&golden.LintCmd, lints)
	}
	tests = firstNonempty(cfg.TestCmd, tests)
	lints = firstNonempty(cfg.LintCmd, lints)
	test, lint := "", ""
	if tests != nil {
		test = *tests
	}
	if lints != nil {
		lint = *lints
	}
	repo := v.WorkspaceID
	if it.WorktreePath != nil {
		if selected, e := r.gitHost.ResolveRepoForCWD(ctx, v.WorkspaceID, *it.WorktreePath); e == nil && selected != nil {
			repo = *selected
		}
	}
	status := ""
	if it.Scoring != nil {
		status = it.Scoring.ProofStatus
	}
	name := "regression: " + v.SourceSkill
	if q.Name != nil && strings.TrimSpace(*q.Name) != "" {
		name = *q.Name
	}
	input := skillmodel.GoldenTaskInput{Name: name, Prompt: v.Task, Skill: v.SourceSkill, TestCmd: test, LintCmd: lint, BuildCmd: "", Rubric: fmt.Sprintf("Regression captured from eval %s iter %d (proof was '%s'). The produced change must keep the test command passing.", id, it.Iter, status), Tags: []string{"regression"}, Enabled: true}
	return r.o.Golden.Create(ctx, v.WorkspaceID, repo, input, "regression", &id, &itID, user.ID)
}
func (r *Runtime) ImplDiff(parent context.Context, user identity.User, id, itID string) (skillmodel.ImplDiffResp, error) {
	ctx, done, e := r.admit(parent)
	if e != nil {
		return skillmodel.ImplDiffResp{}, e
	}
	defer done()
	v, e := r.o.Evals.GetEval(ctx, id)
	if e != nil {
		return skillmodel.ImplDiffResp{}, e
	}
	if e = r.o.Roles.Check(ctx, user, v.WorkspaceID, auth.Viewer); e != nil {
		return skillmodel.ImplDiffResp{}, e
	}
	it, e := findIteration(v, itID)
	if e != nil {
		return skillmodel.ImplDiffResp{}, e
	}
	if it.WorktreePath == nil {
		return skillmodel.ImplDiffResp{}, nil
	}
	if _, e = os.Stat(*it.WorktreePath); e != nil {
		return skillmodel.ImplDiffResp{Diff: "(worktree no longer available)"}, nil
	}
	diff, truncated, e := r.gitHost.WorkingDiffWithUntrackedCapped(ctx, *it.WorktreePath, 200*1024)
	if e != nil {
		return skillmodel.ImplDiffResp{}, e
	}
	if truncated {
		diff += "\n… (diff truncated)"
	}
	return skillmodel.ImplDiffResp{Diff: diff, Truncated: truncated}, nil
}
