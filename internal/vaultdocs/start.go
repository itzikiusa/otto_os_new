package vaultdocs

import (
	"context"
	"fmt"
	"otto/internal/auth"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/workspaces"
	"strings"
)

func prepareRun(workspace string, vaultID int64, req RunRequest, fallback string) (Run, []writerSpec, writerSpec, []string, error) {
	fail := func(detail string) (Run, []writerSpec, writerSpec, []string, error) {
		return Run{}, nil, writerSpec{}, nil, core.Error{Kind: core.Invalid, Detail: detail}
	}
	if strings.TrimSpace(req.Prompt) == "" {
		return fail("prompt is required")
	}
	if len(req.Agents) == 0 || len(req.Agents) > 4 {
		return fail("agents must be 1..=4")
	}
	if req.Review != nil {
		if e := ValidateReviewRequest(*req.Review); e != nil {
			return fail(e.Error())
		}
	}
	rawTarget := ""
	if req.TargetDir != nil {
		rawTarget = *req.TargetDir
	}
	target, e := NormalizeTargetDir(rawTarget)
	if e != nil {
		return Run{}, nil, writerSpec{}, nil, e
	}
	resolve := func(explicit string) string { return meta.ResolveProvider([]string{explicit, fallback}) }
	writers := make([]writerSpec, 0, len(req.Agents))
	agents := make([]Agent, 0, len(req.Agents))
	for i, a := range req.Agents {
		spec := writerSpec{provider: resolve(a.Provider), model: filterModel(a.Model)}
		writers = append(writers, spec)
		agents = append(agents, Agent{Index: uint(i), Name: fmt.Sprintf("writer-%d · %s", i+1, spec.provider), Provider: spec.provider, Model: cloneString(spec.model), State: "pending", Drafts: []string{}})
	}
	sum := writerSpec{provider: resolve("")}
	if req.Summarizer != nil {
		if req.Summarizer.Provider != nil {
			sum.provider = resolve(*req.Summarizer.Provider)
		}
		sum.model = filterModel(req.Summarizer.Model)
	}
	sumState := "skipped"
	if len(writers) > 1 {
		sumState = "pending"
	}
	review := DefaultReview()
	if req.Review != nil {
		review.State = "pending"
		review.MaxIterations = req.Review.MaxIterations
		for i, r := range req.Review.Reviewers {
			var focus *string
			if r.Focus != nil {
				v := strings.TrimSpace(*r.Focus)
				if v != "" {
					focus = &v
				}
			}
			review.Reviewers = append(review.Reviewers, Reviewer{Index: uint(i), Provider: resolve(r.Provider), Model: filterModel(r.Model), Skill: strings.TrimSpace(r.Skill), Focus: focus, State: "pending", Findings: []Finding{}})
		}
	}
	skills := []string{}
	seen := map[string]bool{}
	for _, raw := range req.Skills {
		name := strings.TrimSpace(raw)
		safe := name != "" && len(name) <= 64
		for _, r := range name {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
				safe = false
				break
			}
		}
		if safe && !seen[name] {
			seen[name] = true
			skills = append(skills, name)
			if len(skills) == 4 {
				break
			}
		}
	}
	run := Run{ID: core.NewID(), WorkspaceID: workspace, VaultID: vaultID, Kind: "docs", Prompt: req.Prompt, TargetDir: target, State: "running", Agents: agents, Summarizer: Summarizer{Provider: sum.provider, Model: cloneString(sum.model), State: sumState}, Review: review, Written: []string{}, StartedAt: chronotime.Now().RFC3339()}
	return run, writers, sum, skills, nil
}
func (s *Service) StartRun(ctx context.Context, u identity.User, workspace string, vaultID int64, req RunRequest) (Run, error) {
	done, e := s.admitOperation()
	if e != nil {
		return Run{}, e
	}
	defer done()
	if e = s.checkRole(ctx, u, workspace, auth.Editor); e != nil {
		return Run{}, e
	}
	v, e := s.vault.GetScoped(ctx, workspace, vaultID)
	if e != nil {
		return Run{}, e
	}
	ws, e := workspaces.New(s.store).Get(ctx, workspace)
	if e != nil {
		return Run{}, e
	}
	// Source validation precedes reading provider preferences. A malformed run
	// must report its own contract error even if preference storage is broken.
	if strings.TrimSpace(req.Prompt) == "" {
		return Run{}, core.Error{Kind: core.Invalid, Detail: "prompt is required"}
	}
	if len(req.Agents) == 0 || len(req.Agents) > 4 {
		return Run{}, core.Error{Kind: core.Invalid, Detail: "agents must be 1..=4"}
	}
	if req.Review != nil {
		if e = ValidateReviewRequest(*req.Review); e != nil {
			return Run{}, core.Error{Kind: core.Invalid, Detail: e.Error()}
		}
	}
	rawTarget := ""
	if req.TargetDir != nil {
		rawTarget = *req.TargetDir
	}
	if _, e = NormalizeTargetDir(rawTarget); e != nil {
		return Run{}, e
	}
	fallback, e := s.resolver.Resolve(ctx, &ws, nil)
	if e != nil {
		return Run{}, e
	}
	run, writers, sum, skills, e := prepareRun(workspace, vaultID, req, fallback)
	if e != nil {
		return Run{}, e
	}
	if e = s.insertRun(ctx, run); e != nil {
		s.logger.Warn("vault_docs: persist new run", "run", run.ID, "error", e)
	}
	if !s.spawn(func() {
		defer func() {
			if r := recover(); r != nil {
				s.finishRun(run.ID, "error", runtimeText(fmt.Sprintf("docs run panicked: %v", r)))
				s.finalizeRun(context.Background(), run.ID)
			}
		}()
		s.runDocs(ws, u, v, run.ID, req.Prompt, run.TargetDir, writers, sum, skills)
	}) {
		return Run{}, core.Error{Kind: core.Internal, Detail: "vault docs service closed"}
	}
	return cloneRun(run), nil
}
