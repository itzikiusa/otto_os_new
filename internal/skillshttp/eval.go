package skillshttp

import (
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/mcp/caller"
	"otto/internal/skillmodel"
	"otto/internal/sourceform"
	"strconv"
	"strings"
)

type evalQuery struct {
	summary, cursor, skill *string
	limit                  uint32
}

func parseEvalQuery(w http.ResponseWriter, r *http.Request) (evalQuery, bool) {
	q := evalQuery{limit: 200}
	seen := map[string]bool{}
	for _, pair := range sourceform.Pairs(r.URL.RawQuery) {
		key, v := pair.Key, pair.Value
		switch key {
		case "summary", "cursor", "skill", "limit":
		default:
			continue
		}
		if seen[key] {
			httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `"+key+"`")
			return q, false
		}
		seen[key] = true
		switch key {
		case "summary":
			q.summary = &v
		case "cursor":
			q.cursor = &v
		case "skill":
			q.skill = &v
		case "limit":
			n, e := strconv.ParseUint(strings.TrimPrefix(v, "+"), 10, 32)
			if e != nil {
				reason := "invalid digit found in string"
				if v == "" {
					reason = "cannot parse integer from empty string"
				} else if num, ok := e.(*strconv.NumError); ok && num.Err == strconv.ErrRange {
					reason = "number too large to fit in target type"
				}
				httpjson.Text(w, 400, "Failed to deserialize query string: limit: "+reason)
				return q, false
			}
			q.limit = uint32(n)
		}
	}
	return q, true
}
func (h *Handler) handleEval(w http.ResponseWriter, r *http.Request, a auth.Context, b HTTPBinding, p map[string]string) {
	ctx := r.Context()
	runtime := h.o.Eval
	var value any
	var e error
	switch b.Pattern {
	case "/api/v1/workspaces/{id}/skill-evaluations":
		if b.Method == "POST" {
			q, ok := decode[skillmodel.StartSkillEvalReq](w, r)
			if !ok {
				return
			}
			value, e = runtime.Start(ctx, a.EffectiveUser, p["id"], q)
		} else {
			q, ok := parseEvalQuery(w, r)
			if !ok {
				return
			}
			if q.summary != nil && (*q.summary == "1" || *q.summary == "true") {
				if e = h.o.Roles.Check(ctx, a.EffectiveUser, p["id"], auth.Viewer); e == nil {
					if q.skill != nil && *q.skill == "" {
						q.skill = nil
					}
					if q.cursor != nil && *q.cursor == "" {
						q.cursor = nil
					}
					value, e = h.o.Evals.ListSummaries(ctx, p["id"], q.skill, q.limit, q.cursor)
				}
			} else {
				value, e = runtime.List(ctx, a.EffectiveUser, p["id"])
			}
		}
	case "/api/v1/workspaces/{id}/skill-sources":
		value, e = runtime.Sources(ctx, a.EffectiveUser, p["id"])
	case "/api/v1/skill-evaluations/{id}":
		if b.Method == "DELETE" {
			e = runtime.Delete(ctx, a.EffectiveUser, p["id"])
			if e == nil {
				w.WriteHeader(204)
				return
			}
		} else {
			value, e = runtime.Get(ctx, a.EffectiveUser, p["id"])
		}
	case "/api/v1/skill-evaluations/{id}/cancel":
		value, e = runtime.Cancel(ctx, a.EffectiveUser, p["id"])
	case "/api/v1/skill-evaluations/{id}/promote":
		q, ok := decode[skillmodel.PromoteSkillReq](w, r)
		if !ok {
			return
		}
		value, e = runtime.Promote(ctx, a, p["id"], q)
	case "/api/v1/skill-evaluations/{id}/promote-gate":
		var iteration *string
		for _, pair := range sourceform.Pairs(r.URL.RawQuery) {
			if pair.Key == "iteration_id" {
				v := pair.Value
				iteration = &v
			}
		}
		value, e = runtime.PromoteGate(ctx, a.EffectiveUser, p["id"], iteration)
	case "/api/v1/skill-evaluations/{id}/iterations/{iter_id}/score":
		value, e = runtime.IterationScore(ctx, a.EffectiveUser, p["id"], p["iter_id"])
	case "/api/v1/skill-evaluations/{id}/iterations/{iter_id}/proof-pack":
		value, e = runtime.IterationProof(ctx, a.EffectiveUser, p["id"], p["iter_id"])
	case "/api/v1/skill-evaluations/{id}/iterations/{iter_id}/diff":
		value, e = runtime.ImplDiff(ctx, a.EffectiveUser, p["id"], p["iter_id"])
	case "/api/v1/skill-evaluations/{id}/iterations/{iter_id}/rate":
		q, ok := decode[skillmodel.RateIterationReq](w, r)
		if !ok {
			return
		}
		value, e = runtime.Rate(ctx, a.EffectiveUser, p["id"], p["iter_id"], q)
	case "/api/v1/skill-evaluations/{id}/iterations/{iter_id}/regression":
		q, ok := decode[skillmodel.RegressionReq](w, r)
		if !ok {
			return
		}
		value, e = runtime.Regression(ctx, a.EffectiveUser, p["id"], p["iter_id"], q)
	case "/api/v1/skill-evaluations/{id}/iterations/{iter_id}/agents/{index}/retry":
		index, _ := strconv.ParseUint(p["index"], 10, 64)
		value, e = runtime.RetryValidation(ctx, a.EffectiveUser, p["id"], p["iter_id"], index)
	case "/api/v1/settings/skill-eval":
		if b.Method == "GET" {
			value, e = runtime.Config(ctx)
		} else {
			q, ok := decode[skillmodel.SkillEvalConfig](w, r)
			if !ok {
				return
			}
			if !auth.RootAuthority(ctx, a.EffectiveUser) {
				e = auth.RootRefusal(ctx)
			} else if !caller.IsHuman(a) {
				e = forbidden("a person signed in to Otto must do this — an agent session's, MCP or share credential cannot")
			} else {
				e = runtime.SetConfig(ctx, q)
				value = q
			}
		}
	default:
		e = core.Error{Kind: core.Internal, Detail: "unknown configured Eval operation"}
	}
	if e != nil {
		problem(w, r, e)
	} else {
		send(w, r, 200, value)
	}
}
