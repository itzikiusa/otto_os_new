package skillshttp

import (
	"context"
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/skilleval"
	"otto/internal/skillmodel"
	"otto/internal/sourceform"
	"strings"
)

func goldenInput(q skillmodel.GoldenTaskReq) skillmodel.GoldenTaskInput {
	tags := []string{}
	seen := map[string]bool{}
	for _, t := range q.Tags {
		if !seen[t] {
			seen[t] = true
			tags = append(tags, t)
		}
	}
	return skillmodel.GoldenTaskInput{Name: strings.TrimSpace(q.Name), Prompt: q.Prompt, Skill: q.Skill, TestCmd: q.TestCmd, LintCmd: q.LintCmd, BuildCmd: q.BuildCmd, Rubric: q.Rubric, Tags: tags, Enabled: q.Enabled}
}
func (h *Handler) handleLab(w http.ResponseWriter, r *http.Request, a auth.Context, b HTTPBinding, p map[string]string) {
	ctx := r.Context()
	var value any
	var e error
	switch b.Pattern {
	case "/api/v1/workspaces/{id}/golden-tasks":
		if b.Method == "GET" {
			var repo *string
			// Axum Query<HashMap<String,String>> uses source form decoding;
			// malformed percent is literal, invalid UTF8 is lossy, last wins.
			for _, pair := range sourceform.Pairs(r.URL.RawQuery) {
				if pair.Key == "repo_key" {
					v := pair.Value
					repo = &v
				}
			}
			if e = h.o.Roles.Check(ctx, a.EffectiveUser, p["id"], auth.Viewer); e == nil {
				value, e = h.o.Golden.List(ctx, p["id"], repo)
			}
		} else {
			q, ok := decode[skillmodel.GoldenTaskReq](w, r)
			if !ok {
				return
			}
			e = h.o.Roles.Check(ctx, a.EffectiveUser, p["id"], auth.Editor)
			if e == nil && strings.TrimSpace(q.Name) == "" {
				e = core.Error{Kind: core.Invalid, Detail: "name is required"}
			}
			if e == nil && strings.TrimSpace(q.Prompt) == "" {
				e = core.Error{Kind: core.Invalid, Detail: "prompt is required"}
			}
			if e == nil {
				repo := p["id"]
				if q.RepoKey != nil && strings.TrimSpace(*q.RepoKey) != "" {
					repo = *q.RepoKey
				}
				value, e = h.o.Golden.Create(ctx, p["id"], repo, goldenInput(q), "manual", nil, nil, a.EffectiveUser.ID)
			}
		}
	case "/api/v1/golden-tasks/{id}":
		var q skillmodel.GoldenTaskReq
		if b.Method == "PUT" {
			var ok bool
			q, ok = decode[skillmodel.GoldenTaskReq](w, r)
			if !ok {
				return
			}
		}
		existing, err := h.o.Golden.Get(ctx, p["id"])
		e = err
		need := auth.Viewer
		if b.Method != "GET" {
			need = auth.Editor
		}
		if e == nil {
			e = h.o.Roles.Check(ctx, a.EffectiveUser, existing.WorkspaceID, need)
		}
		if e == nil {
			switch b.Method {
			case "GET":
				value = existing
			case "PUT":
				value, e = h.o.Golden.Update(ctx, p["id"], goldenInput(q))
			case "DELETE":
				e = h.o.Golden.Delete(ctx, p["id"])
				if e == nil {
					w.WriteHeader(204)
					return
				}
			}
		}
	case "/api/v1/golden-tasks/{id}/run":
		q, ok := decode[skillmodel.RunGoldenReq](w, r)
		if !ok {
			return
		}
		value, e = h.o.Eval.RunGolden(ctx, a.EffectiveUser, p["id"], q)
	case "/api/v1/workspaces/{id}/eval-matrices":
		if b.Method == "POST" {
			q, ok := decode[skillmodel.StartMatrixReq](w, r)
			if !ok {
				return
			}
			value, e = h.o.Eval.StartMatrix(ctx, a.EffectiveUser, p["id"], q)
		} else if e = h.o.Roles.Check(ctx, a.EffectiveUser, p["id"], auth.Viewer); e == nil {
			value, e = h.o.Matrices.List(ctx, p["id"])
		}
	case "/api/v1/eval-matrices/{id}/cancel":
		value, e = h.o.Eval.CancelMatrix(ctx, a.EffectiveUser, p["id"])
	case "/api/v1/eval-matrices/{id}":
		matrix, err := h.o.Matrices.Get(ctx, p["id"])
		e = err
		if e == nil {
			e = h.o.Roles.Check(ctx, a.EffectiveUser, matrix.WorkspaceID, auth.Viewer)
		}
		if e == nil {
			value = h.matrixView(ctx, matrix)
		}
	}
	if e != nil {
		problem(w, r, e)
	} else {
		send(w, r, 200, value)
	}
}
func (h *Handler) matrixView(ctx context.Context, m skillmodel.EvalMatrix) skillmodel.EvalMatrix {
	return skilleval.MatrixView(ctx, h.o.Evals, h.o.Matrices, m)
}
