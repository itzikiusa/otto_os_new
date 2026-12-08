package skilleval

import (
	"context"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/skillmodel"
	"otto/internal/skillrepo"
	"strings"
)

func validateMatrixShape(q skillmodel.StartMatrixReq) (uint64, error) {
	n := uint64(len(q.Providers))
	for _, size := range []int{len(q.Skills), len(q.Prompts)} {
		if n > 64 || uint64(size) > 64 || n*uint64(size) > 64 {
			return 0, core.Error{Kind: core.Invalid, Detail: "a matrix requires 1 to 64 provider × skill × prompt cells"}
		}
		n *= uint64(size)
	}
	if n == 0 {
		return 0, core.Error{Kind: core.Invalid, Detail: "a matrix requires 1 to 64 provider × skill × prompt cells"}
	}
	unique := func(values []string) bool {
		seen := map[string]bool{}
		for _, v := range values {
			if strings.TrimSpace(v) == "" || seen[v] {
				return false
			}
			seen[v] = true
		}
		return true
	}
	skills, prompts := []string{}, []string{}
	for _, s := range q.Skills {
		skills = append(skills, s.Reference)
	}
	for _, p := range q.Prompts {
		prompts = append(prompts, p.Label)
	}
	if !unique(q.Providers) || !unique(skills) || !unique(prompts) {
		return 0, core.Error{Kind: core.Invalid, Detail: "matrix providers, skill names and prompt labels must be non-empty and unique"}
	}
	return n, nil
}
func goldenRequest(g skillmodel.GoldenTask, q skillmodel.RunGoldenReq) skillmodel.StartSkillEvalReq {
	mode := strings.TrimSpace(q.Mode)
	if mode == "" {
		mode = "score_only"
	}
	provider := ""
	if q.Provider != nil {
		provider = *q.Provider
	}
	return skillmodel.StartSkillEvalReq{Source: skillmodel.SkillSourceReq{Kind: "library", Reference: g.Skill}, Task: g.Prompt, ImplCLI: provider, Validations: []skillmodel.SkillEvalValidationCfg{}, Iterations: 1, ValidatorPasses: 1, Mode: mode, GoldenTaskID: &g.ID, Target: q.Target, TestCmd: &g.TestCmd, LintCmd: &g.LintCmd}
}
func matrixCellRequest(q skillmodel.StartMatrixReq, provider string, skill skillmodel.SkillSourceReq, prompt skillmodel.MatrixPrompt) skillmodel.StartSkillEvalReq {
	mode := strings.TrimSpace(q.Mode)
	if mode == "" {
		mode = "generate"
	}
	return skillmodel.StartSkillEvalReq{Source: skill, Task: prompt.Task, ImplCLI: provider, Validations: q.Validations, Iterations: max(q.Iterations, 1), BaseRef: q.BaseRef, ValidatorPasses: 1, Mode: mode, GoldenTaskID: prompt.GoldenTaskID, Target: q.Target, TestCmd: q.TestCmd, LintCmd: q.LintCmd, Weights: q.Weights}
}
func (r *Runtime) RunGolden(parent context.Context, user identity.User, id string, q skillmodel.RunGoldenReq) (skillmodel.SkillEval, error) {
	ctx, done, e := r.admit(parent)
	if e != nil {
		return skillmodel.SkillEval{}, e
	}
	defer done()
	g, e := r.o.Golden.Get(ctx, id)
	if e != nil {
		return skillmodel.SkillEval{}, e
	}
	if e = r.o.Roles.Check(ctx, user, g.WorkspaceID, auth.Editor); e != nil {
		return skillmodel.SkillEval{}, e
	}
	return r.launch(ctx, user, g.WorkspaceID, goldenRequest(g, q), nil, nil)
}
func (r *Runtime) StartMatrix(parent context.Context, user identity.User, workspace string, q skillmodel.StartMatrixReq) (skillmodel.EvalMatrix, error) {
	ctx, done, e := r.admit(parent)
	if e != nil {
		return skillmodel.EvalMatrix{}, e
	}
	defer done()
	if e = r.o.Roles.Check(ctx, user, workspace, auth.Editor); e != nil {
		return skillmodel.EvalMatrix{}, e
	}
	total, e := validateMatrixShape(q)
	if e != nil {
		return skillmodel.EvalMatrix{}, e
	}
	for _, p := range q.Providers {
		for _, s := range q.Skills {
			for _, prompt := range q.Prompts {
				cell := matrixCellRequest(q, p, s, prompt)
				if _, _, e = validateRequest(ctx, r.sources(), r.o.Golden, workspace, &cell); e != nil {
					return skillmodel.EvalMatrix{}, e
				}
			}
		}
	}
	sample := matrixCellRequest(q, q.Providers[0], q.Skills[0], q.Prompts[0])
	units, e := WorkUnits(sample)
	if e != nil {
		return skillmodel.EvalMatrix{}, e
	}
	if units > 256 || total*units > 256 {
		return skillmodel.EvalMatrix{}, core.Error{Kind: core.Invalid, Detail: "a matrix allows at most 256 implementation/validation steps"}
	}
	skills := []string{}
	for _, s := range q.Skills {
		skills = append(skills, s.Reference)
	}
	mode := strings.TrimSpace(q.Mode)
	if mode == "" {
		mode = "generate"
	}
	m, e := r.o.Matrices.Create(ctx, workspace, strings.TrimSpace(q.Name), mode, workspace, q.Providers, skills, q.Prompts, user.ID)
	if e != nil {
		return m, e
	}
	failed := false
	for _, p := range q.Providers {
		for _, s := range q.Skills {
			for _, prompt := range q.Prompts {
				dims := [3]string{p, s.Reference, prompt.Label}
				if _, e = r.launch(ctx, user, workspace, matrixCellRequest(q, p, s, prompt), &m.ID, &dims); e != nil {
					failed = true
				}
			}
		}
	}
	if failed {
		if e = r.o.Matrices.SetStatus(ctx, m.ID, "error"); e != nil {
			return m, e
		}
		return r.o.Matrices.Get(ctx, m.ID)
	}
	return m, nil
}

// MatrixView is the shared source lazy projection used by HTTP reads and cancel.
// Cell read failure is intentionally an empty projection; cancel's prior read is
// fallible and must succeed before any matrix status is persisted.
func MatrixView(ctx context.Context, evals *skillrepo.EvalsRepo, matrices *skillrepo.MatricesRepo, m skillmodel.EvalMatrix) skillmodel.EvalMatrix {
	rows, e := evals.ListForMatrix(ctx, m.ID)
	if e != nil {
		rows = []skillmodel.SkillEval{}
	}
	expected := uint64(len(m.Providers))
	for _, n := range []int{len(m.Skills), len(m.Prompts)} {
		if uint64(n) != 0 && expected > ^uint64(0)/uint64(n) {
			expected = ^uint64(0)
		} else {
			expected *= uint64(n)
		}
	}
	terminal := expected > 0 && uint64(len(rows)) == expected
	allDone := true
	m.Cells = []skillmodel.MatrixCell{}
	text := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	for _, v := range rows {
		if v.Status == skillmodel.EvalRunning {
			terminal = false
		}
		if v.Status != skillmodel.EvalDone {
			allDone = false
		}
		status := ""
		for _, it := range v.Iterations {
			if v.BestIteration != nil && it.Iter == *v.BestIteration && it.Scoring != nil {
				status = it.Scoring.ProofStatus
				break
			}
		}
		m.Cells = append(m.Cells, skillmodel.MatrixCell{EvalID: v.ID, Provider: text(v.DimProvider), Skill: text(v.DimSkill), Prompt: text(v.DimPrompt), Status: string(v.Status), CompositeScore: v.CompositeScore, ProofStatus: status, BestIteration: v.BestIteration})
	}
	if terminal && m.Status == "running" {
		m.Status = "error"
		if allDone {
			m.Status = "done"
		}
		_ = matrices.SetStatus(ctx, m.ID, m.Status)
	}
	return m
}
func (r *Runtime) CancelMatrix(parent context.Context, user identity.User, id string) (skillmodel.EvalMatrix, error) {
	ctx, done, e := r.admit(parent)
	if e != nil {
		return skillmodel.EvalMatrix{}, e
	}
	defer done()
	m, e := r.o.Matrices.Get(ctx, id)
	if e != nil {
		return m, e
	}
	if e = r.o.Roles.Check(ctx, user, m.WorkspaceID, auth.Editor); e != nil {
		return m, e
	}
	cells, e := r.o.Evals.ListForMatrix(ctx, id)
	if e != nil {
		return m, e
	}
	for _, v := range cells {
		if v.Status == skillmodel.EvalRunning {
			if e = r.cancelRun(ctx, v.ID); e != nil {
				return m, e
			}
		}
	}
	if e = r.o.Matrices.SetStatus(ctx, id, "cancelled"); e != nil {
		return m, e
	}
	m, e = r.o.Matrices.Get(ctx, id)
	if e != nil {
		return m, e
	}
	return MatrixView(ctx, r.o.Evals, r.o.Matrices, m), nil
}
