package skilleval

import (
	"context"
	"fmt"
	"math"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/rustutf8"
	"otto/internal/skillevalcore"
	"otto/internal/skillevalscore"
	"otto/internal/skillmodel"
	"otto/internal/transcript"
	"otto/internal/workspaces"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
)

type validationRun struct{ validation, provider, criteria string }
type validationResult struct {
	index    int
	score    float64
	findings []skillmodel.EvalFinding
	ok       bool
}

func outputPath(temp, id string, iter uint32, slot string) string {
	return transcript.JoinPath(temp, fmt.Sprintf("otto-skilleval-%s-%d-%s-%s.txt", id, iter, slot, core.NewID()))
}
func firstNonempty(opts ...*string) *string {
	for _, v := range opts {
		if v != nil && strings.TrimSpace(*v) != "" {
			s := *v
			return &s
		}
	}
	return nil
}
func (r *Runtime) validatorDiff(ctx context.Context, path string) *string {
	diff, cut, e := r.gitHost.DiffHeadCapped(ctx, path, 24004)
	if e != nil {
		return nil
	}
	if cut {
		diff += "\n… (diff truncated; inspect the repository for remaining changes)"
	}
	return &diff
}
func collectValidationResults(ch <-chan validationResult, count int, names []string) ([]float64, []skillevalcore.DimensionFinding) {
	scores := []float64{}
	findings := []skillevalcore.DimensionFinding{}
	for i := 0; i < count; i++ {
		v := <-ch
		if !v.ok {
			continue
		}
		scores = append(scores, v.score)
		label := ""
		if v.index >= 0 && v.index < len(names) {
			label = names[v.index]
		}
		for _, f := range v.findings {
			findings = append(findings, skillevalcore.DimensionFinding{Validation: label, Finding: f})
		}
	}
	return scores, findings
}
func (r *Runtime) runEval(ctx context.Context, flag *atomic.Bool, id string, ws workspaces.Workspace, user identity.User, q skillmodel.StartSkillEvalReq) error {
	if q.Mode == "score_only" {
		return r.scoreOnly(ctx, flag, id, ws, q)
	}
	resolved, e := r.sources().Resolve(ctx, q.Source)
	if e != nil {
		return e
	}
	repo, scratch, e := r.worktrees().ResolveBase(ctx, ws.RootPath)
	if e != nil {
		return e
	}
	base := "HEAD"
	if !scratch && q.BaseRef != nil {
		base = *q.BaseRef
	}
	improver := skillmodel.SkillEvalImproverCfg{Provider: q.ImplCLI}
	if q.Improver != nil {
		improver = *q.Improver
	}
	iterations := q.Iterations
	if iterations < 1 {
		iterations = 1
	}
	passes := q.ValidatorPasses
	if passes < 1 {
		passes = 1
	}
	if passes > 3 {
		passes = 3
	}
	providers := map[string]bool{q.ImplCLI: true, improver.Provider: true}
	for _, v := range q.Validations {
		if len(v.Providers) == 0 {
			providers[q.ImplCLI] = true
		} else {
			for _, p := range v.Providers {
				providers[p] = true
			}
		}
	}
	keys := []string{}
	for p := range providers {
		keys = append(keys, p)
	}
	sort.Strings(keys)
	for _, p := range keys {
		_ = r.o.Trust.Ensure(p, repo)
	}
	nextSkill := resolved.Body
	var nextBase *uint32
	history := []skillevalcore.HistoryEntry{}
	cfg := r.loadConfig(ctx)
	golden, e := goldenForWorkspace(ctx, r.o.Golden, ws.ID, q.GoldenTaskID)
	if e != nil {
		return e
	}
	weights := cfg.Weights
	if q.Weights != nil {
		weights = *q.Weights
	}
	var goldenTest, goldenLint *string
	if golden != nil {
		goldenTest = &golden.TestCmd
		goldenLint = &golden.LintCmd
	}
	testCmd := firstNonempty(q.TestCmd, goldenTest, &cfg.DefaultTestCmd)
	lintCmd := firstNonempty(q.LintCmd, goldenLint, &cfg.DefaultLintCmd)
	snapshot, e := r.o.Evals.GetEval(ctx, id)
	if e != nil {
		return e
	}
	driver := captureDriver{Manager: r.o.Manager, Roots: r.o.Roots}
	for iter := uint32(1); iter <= iterations; iter++ {
		if flag.Load() || ctx.Err() != nil {
			return nil
		}
		body := nextSkill
		name := skillevalcore.SanitizeName(fmt.Sprintf("%s-run-%s-iter%d", resolved.Name, skillevalcore.ShortID(id), iter))
		seeded := []skillmodel.EvalValidationState{}
		runs := []validationRun{}
		for _, v := range q.Validations {
			ps := v.Providers
			if len(ps) == 0 {
				ps = []string{q.ImplCLI}
			}
			for _, p := range ps {
				display := v.Name
				if len(ps) > 1 {
					display += " · " + p
				}
				seeded = append(seeded, skillmodel.EvalValidationState{Validation: v.Name, Name: display, Provider: p, Model: v.Model, Status: "pending", Findings: []skillmodel.EvalFinding{}})
				runs = append(runs, validationRun{v.Name, p, v.Criteria})
			}
		}
		it, e := r.o.Evals.AddIteration(ctx, id, iter, nextBase, name, body, q.ImplCLI, seeded)
		if e != nil {
			return e
		}
		dest := r.managedPath(id, "iter"+strconv.FormatUint(uint64(iter), 10))
		if e = r.worktrees().Add(ctx, repo, base, dest); e != nil {
			_ = r.o.Evals.SetIterStatus(ctx, it.ID, "error", "worktree: "+e.Error())
			return e
		}
		skillevalcore.InstallSkill(dest, name, body)
		// Source PathBuf stays raw for Git/install, then to_string_lossy feeds sessions and SQL.
		dest = rustutf8.Lossy([]byte(dest))
		_ = r.o.Trust.Ensure(q.ImplCLI, dest)
		for _, v := range runs {
			_ = r.o.Trust.Ensure(v.provider, dest)
		}
		if e = r.o.Evals.SetIterStatus(ctx, it.ID, "implementing", "running implementation agent"); e != nil {
			return e
		}
		out := r.outputPath(id, iter, "impl")
		outcome := driver.run(ctx, ws, user, q.ImplCLI, dest, skillevalcore.BuildImplPrompt(name, body, q.Task, out), out, implementationTimeout, false, flag, liveSlot{Repo: r.o.Evals, IterID: it.ID, Worktree: &dest})
		summary, e := skillevalcore.ImplementationSummary(outcome)
		if e != nil {
			_ = r.o.Evals.SetIterStatus(ctx, it.ID, "error", e.Error())
			return e
		}
		if e = r.o.Evals.SetIterImpl(ctx, it.ID, outcome.SessionID, summary, &dest); e != nil {
			return e
		}
		if e = r.o.Evals.SetIterStatus(ctx, it.ID, "validating", "running validation agents"); e != nil {
			return e
		}
		diff := r.validatorDiff(ctx, dest)
		completed := make(chan validationResult, len(runs))
		names := make([]string, len(seeded))
		for i, v := range seeded {
			names[i] = v.Name
		}
		for index, run := range runs {
			go func(index int, run validationRun) {
				result := validationResult{index: index}
				defer func() {
					if recover() != nil {
						result.ok = false
					}
					completed <- result
				}()
				base := seeded[index]
				scores := []float64{}
				union := []skillmodel.EvalFinding{}
				var last *string
				for pass := uint32(0); pass < passes; pass++ {
					if flag.Load() || ctx.Err() != nil {
						break
					}
					out := r.outputPath(id, iter, fmt.Sprintf("val%d-p%d", index, pass))
					row := base
					outcome := driver.run(ctx, ws, user, run.provider, dest, skillevalcore.BuildValidationPrompt(run.validation, run.criteria, out, diff), out, validationTimeout, true, flag, liveSlot{Repo: r.o.Evals, IterID: it.ID, Index: uint64(index), Agent: &row})
					if outcome.SessionID != nil {
						last = outcome.SessionID
					}
					skillevalcore.RecordValidationPass(outcome, &scores, &union)
				}
				final := skillevalcore.FinishValidation(base, last, scores, union, passes)
				_ = r.o.Evals.SetIterAgentAt(context.WithoutCancel(ctx), it.ID, uint64(index), final)
				result.score = final.Score
				result.findings = final.Findings
				result.ok = true
			}(index, run)
		}
		scores, findings := collectValidationResults(completed, len(runs), names)
		score := float64(100)
		if len(scores) > 0 {
			score = 0
			for _, s := range scores {
				score += s
			}
			score /= float64(len(scores))
		}
		if e = r.o.Evals.SetIterScore(ctx, it.ID, score); e != nil {
			return e
		}
		history = append(history, skillevalcore.HistoryEntry{Index: iter, Body: body, Score: score})
		if current, e := r.o.Evals.GetIteration(ctx, it.ID); e == nil {
			_, _, _ = r.o.Scoring.ScoreIteration(ctx, snapshot, current, golden, weights, nil, testCmd, lintCmd, flag)
		}
		if flag.Load() || ctx.Err() != nil {
			return r.o.Evals.SetIterStatus(context.WithoutCancel(ctx), it.ID, "done", fmt.Sprintf("score %.0f · cancelled", score))
		}
		perfect := len(findings) == 0 && len(scores) == len(seeded)
		for _, s := range scores {
			perfect = perfect && s == 100
		}
		if iter < iterations && !perfect {
			if e = r.o.Evals.SetIterStatus(ctx, it.ID, "improving", "running improver agent"); e != nil {
				return e
			}
			out := r.outputPath(id, iter, "improve")
			improved := driver.run(ctx, ws, user, improver.Provider, repo, skillevalcore.BuildImproverPrompt(q.Task, history, findings, out), out, improverTimeout, false, flag, liveSlot{})
			imp, ok := skillevalcore.ParseImprovement(improved.Text)
			if ok && strings.TrimSpace(imp.Skill) != "" {
				chosen := skillevalcore.BestIter(history)
				if imp.BaseIter != nil {
					for _, h := range history {
						if h.Index == *imp.BaseIter {
							chosen = *imp.BaseIter
							break
						}
					}
				}
				old := body
				for _, h := range history {
					if h.Index == chosen {
						old = h.Body
						break
					}
				}
				if e = r.o.Evals.SetIterImprovement(ctx, it.ID, &imp.Skill, imp.Summary, skillevalcore.SimpleDiff(old, imp.Skill)); e != nil {
					return e
				}
				nextSkill = imp.Skill
				nextBase = &chosen
			} else {
				if e = r.o.Evals.SetIterImprovement(ctx, it.ID, nil, "improver produced no usable edit; carried skill forward unchanged", ""); e != nil {
					return e
				}
				nextSkill = body
				chosen := iter
				nextBase = &chosen
			}
		}
		note := fmt.Sprintf("score %.0f", score)
		if perfect {
			note += " · all validations passed"
		}
		if e = r.o.Evals.SetIterStatus(ctx, it.ID, "done", note); e != nil {
			return e
		}
		if perfect {
			break
		}
	}
	release, e := skillevalscore.UpdateGuard(ctx, id)
	if e != nil {
		return e
	}
	defer release()
	current, e := r.o.Evals.GetEval(ctx, id)
	if e != nil {
		return e
	}
	best := uint32(1)
	bestScore := float64(0)
	found := false
	pending := false
	for _, it := range current.Iterations {
		if it.Scoring != nil {
			if it.Scoring.ProofStatus == "pending" {
				pending = true
				continue
			}
			score := it.Scoring.Composite
			if !found || math.IsNaN(score) || math.IsNaN(bestScore) || score >= bestScore {
				best = it.Iter
				bestScore = score
				found = true
			}
		}
	}
	if !found && pending {
		return core.Error{Kind: core.Conflict, Detail: "rating evidence publication is pending; retry the rating"}
	}
	var composite *float64
	if found {
		composite = &bestScore
	} else {
		for i, h := range history {
			if i == 0 || math.IsNaN(h.Score) || math.IsNaN(bestScore) || h.Score >= bestScore {
				best = h.Index
				bestScore = h.Score
			}
		}
	}
	return r.o.Evals.SetScoredSummary(ctx, id, skillevalcore.BuildSummary(resolved.Name, history, best, bestScore), best, bestScore, composite)
}
func (r *Runtime) scoreOnly(ctx context.Context, flag *atomic.Bool, id string, ws workspaces.Workspace, q skillmodel.StartSkillEvalReq) error {
	v, e := r.o.Evals.GetEval(ctx, id)
	if e != nil {
		return e
	}
	cfg := r.loadConfig(ctx)
	golden, e := goldenForWorkspace(ctx, r.o.Golden, ws.ID, q.GoldenTaskID)
	if e != nil {
		return e
	}
	weights := cfg.Weights
	if q.Weights != nil {
		weights = *q.Weights
	}
	var gt, gl *string
	if golden != nil {
		gt = &golden.TestCmd
		gl = &golden.LintCmd
	}
	test := firstNonempty(q.TestCmd, gt, &cfg.DefaultTestCmd)
	lint := firstNonempty(q.LintCmd, gl, &cfg.DefaultLintCmd)
	target := skillmodel.EvalTarget{Kind: "working"}
	if q.Target != nil {
		target = *q.Target
	}
	base := "HEAD"
	if q.BaseRef != nil {
		base = *q.BaseRef
	}
	worktree := ws.RootPath
	var diffBase *string
	switch target.Kind {
	case "path":
		if target.Path == nil || strings.TrimSpace(*target.Path) == "" {
			return core.Error{Kind: core.Invalid, Detail: "target.path is required for kind=path"}
		}
		worktree = *target.Path
	case "branch":
		if target.GitRef == nil || strings.TrimSpace(*target.GitRef) == "" {
			return core.Error{Kind: core.Invalid, Detail: "target.git_ref is required for kind=branch"}
		}
		repo, _, e := r.worktrees().ResolveBase(ctx, ws.RootPath)
		if e != nil {
			return e
		}
		worktree = r.managedPath(id, "score")
		if e = r.worktrees().Add(ctx, repo, *target.GitRef, worktree); e != nil {
			return e
		}
		worktree = rustutf8.Lossy([]byte(worktree))
		diffBase = &base
	}
	it, e := r.o.Evals.AddIteration(ctx, id, 1, nil, "score-only", "", "score-only", []skillmodel.EvalValidationState{})
	if e != nil {
		return e
	}
	if e = r.o.Evals.SetIterStatus(ctx, it.ID, "validating", "scoring target"); e != nil {
		return e
	}
	if e = r.o.Evals.SetIterImpl(ctx, it.ID, nil, "score-only run (no agent)", &worktree); e != nil {
		return e
	}
	it, e = r.o.Evals.GetIteration(ctx, it.ID)
	if e != nil {
		return e
	}
	if _, _, e = r.o.Scoring.ScoreIteration(ctx, v, it, golden, weights, diffBase, test, lint, flag); e != nil {
		return e
	}
	release, e := skillevalscore.UpdateGuard(ctx, id)
	if e != nil {
		return e
	}
	defer release()
	it, e = r.o.Evals.GetIteration(ctx, it.ID)
	if e != nil {
		return e
	}
	if it.Scoring == nil || it.Scoring.ProofStatus == "pending" {
		return core.Error{Kind: core.Internal, Detail: "scoring did not publish a result; retry pending rating"}
	}
	score := it.Scoring.Composite
	if e = r.o.Evals.SetIterScore(ctx, it.ID, score); e != nil {
		return e
	}
	if e = r.o.Evals.SetIterStatus(ctx, it.ID, "done", fmt.Sprintf("composite %.0f · proof %s", score, it.Scoring.ProofStatus)); e != nil {
		return e
	}
	return r.o.Evals.SetScoredSummary(ctx, id, fmt.Sprintf("score-only: composite %.0f, proof %s", score, it.Scoring.ProofStatus), 1, score, &score)
}
