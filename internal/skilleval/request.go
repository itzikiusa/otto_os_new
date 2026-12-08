package skilleval

import (
	"context"
	"otto/internal/core"
	"otto/internal/skillmodel"
	"otto/internal/skillrepo"
	"strings"
)

func goldenForWorkspace(ctx context.Context, repo *skillrepo.GoldenTasksRepo, workspace string, id *string) (*skillmodel.GoldenTask, error) {
	if id == nil {
		return nil, nil
	}
	g, e := repo.Get(ctx, *id)
	if e != nil {
		return nil, e
	}
	if g.WorkspaceID != workspace {
		return nil, core.Error{Kind: core.Invalid, Detail: "golden task belongs to another workspace"}
	}
	return &g, nil
}
func validateRequest(ctx context.Context, sources SourceResolver, goldens *skillrepo.GoldenTasksRepo, workspace string, q *skillmodel.StartSkillEvalReq) (string, string, error) {
	switch strings.TrimSpace(q.Mode) {
	case "", "generate":
		q.Mode = "generate"
	case "score_only":
		q.Mode = "score_only"
	default:
		return "", "", core.Error{Kind: core.Invalid, Detail: "mode must be generate or score_only"}
	}
	if _, e := WorkUnits(*q); e != nil {
		return "", "", e
	}
	if q.Iterations == 0 {
		q.Iterations = 1
	}
	golden, e := goldenForWorkspace(ctx, goldens, workspace, q.GoldenTaskID)
	if e != nil {
		return "", "", e
	}
	if q.Mode == "score_only" {
		task := strings.TrimSpace(q.Task)
		if task == "" && golden != nil {
			task = golden.Prompt
		}
		name := q.Source.Reference
		if golden != nil && golden.Skill != "" {
			name = golden.Skill
		}
		if name == "" {
			name = "(score-only)"
		}
		return name, task, nil
	}
	if strings.TrimSpace(q.ImplCLI) == "" {
		return "", "", core.Error{Kind: core.Invalid, Detail: "impl_cli is required for generate mode"}
	}
	if strings.TrimSpace(q.Task) == "" {
		return "", "", core.Error{Kind: core.Invalid, Detail: "task is required"}
	}
	skill, e := sources.Resolve(ctx, q.Source)
	if e != nil {
		return "", "", e
	}
	return skill.Name, strings.TrimSpace(q.Task), nil
}
