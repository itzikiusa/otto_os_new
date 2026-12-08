package workflows

import (
	"encoding/json"
	"fmt"
	"otto/internal/orderedjson"
	"otto/internal/review"
	"strings"
)

const WorkflowReviewContextCap = 48000

type WorkflowReviewPlan struct {
	Threshold                 int64
	Await                     bool
	TimeoutSeconds            uint64
	Providers, Lenses, Goals  []string
	Checks                    []WorkflowReviewCheck
	ConfigOverride            *review.Config
	Weights                   ReviewScoreWeights
	JiraContext, RunContext   *string
	IterationLabel, LabelTail string
}

func workflowParamStrings(raw json.RawMessage, key string) []string {
	p := bindingFields(raw)
	out := []string{}
	var entries []json.RawMessage
	if json.Unmarshal(p[key], &entries) == nil && len(p[key]) > 0 && p[key][0] == '[' {
		for _, item := range entries {
			var v string
			if json.Unmarshal(item, &v) == nil {
				if v = strings.TrimSpace(v); v != "" {
					out = append(out, v)
				}
			}
		}
		return out
	}
	if v, ok := stringSpec(p, key); ok {
		for _, v := range strings.Split(v, ",") {
			if v = strings.TrimSpace(v); v != "" {
				out = append(out, v)
			}
		}
	}
	return out
}
func workflowReviewArray(p map[string]json.RawMessage, key string) ([]any, bool) {
	v, e := orderedjson.Decode(p[key])
	if e != nil {
		return nil, false
	}
	arr, ok := v.([]any)
	return arr, ok
}
func BuildWorkflowReviewPlan(params, input json.RawMessage, files *RunContextFiles, provider string) (WorkflowReviewPlan, []string) {
	p, m := bindingFields(params), bindingFields(input)
	plan := WorkflowReviewPlan{Threshold: int64(unsignedParam(params, "threshold", 80)), Await: true, TimeoutSeconds: max(60, unsignedParam(params, "timeout_s", 18000)), Weights: ReviewWeights(params), IterationLabel: "Review"}
	var await bool
	if json.Unmarshal(p["await"], &await) == nil && string(p["await"]) != "null" {
		plan.Await = await
	}
	plan.Providers = workflowParamStrings(params, "providers")
	plan.Lenses = workflowParamStrings(params, "lenses")
	for _, s := range workflowParamStrings(params, "skills") {
		found := false
		for _, v := range plan.Lenses {
			found = found || v == s
		}
		if !found {
			plan.Lenses = append(plan.Lenses, s)
		}
	}
	if n, ok := m["_iteration"]; ok {
		parsed := unsignedParam(encodeRaw(map[string]json.RawMessage{"n": n}), "n", 0)
		var raw uint64
		if json.Unmarshal(n, &raw) == nil && len(n) > 0 && n[0] >= '0' && n[0] <= '9' {
			plan.IterationLabel = fmt.Sprintf("Review #%d", parsed)
		}
	}
	reviewers, _ := workflowReviewArray(p, "reviewers")
	summarizer, _ := orderedjson.Decode(p["summarizer"])
	checks, ok := p["checks"]
	if !ok {
		checks = m["checks"]
	}
	plan.Checks = ParseWorkflowReviewChecks(checks)
	if len(reviewers) > 0 {
		cfg := review.WorkflowReviewConfigFromJSON(provider, reviewers, summarizer)
		plan.ConfigOverride = &cfg
	} else if len(plan.Providers) > 0 || len(plan.Lenses) > 0 {
		cfg := review.WorkflowReviewConfig(provider, plan.Providers, plan.Lenses)
		plan.ConfigOverride = &cfg
	}
	if len(plan.Checks) > 0 {
		if plan.ConfigOverride == nil {
			cfg := review.WorkflowReviewConfig(provider, nil, nil)
			plan.ConfigOverride = &cfg
		}
		plan.ConfigOverride.Agents = append(plan.ConfigOverride.Agents, WorkflowChecksReviewAgent(provider, plan.Checks))
	}
	goals, ok := workflowReviewArray(p, "goals")
	if !ok {
		goals, _ = workflowReviewArray(m, "goals")
	}
	plan.Goals = []string{}
	for _, v := range goals {
		if s, ok := v.(string); ok {
			plan.Goals = append(plan.Goals, s)
		}
	}
	lenses := plan.Lenses
	if len(reviewers) > 0 {
		lenses = []string{}
		for _, r := range reviewers {
			var v any
			for _, key := range []string{"lens", "skill", "name"} {
				if o, ok := r.(*orderedjson.Object); ok {
					var exists bool
					v, exists = o.Get(key)
					if exists {
						break
					}
				}
			}
			if s, ok := v.(string); ok {
				lenses = append(lenses, s)
			}
		}
	}
	if len(lenses) > 0 {
		plan.LabelTail += " · lenses: " + strings.Join(lenses, ", ")
	}
	if len(plan.Providers) > 0 {
		plan.LabelTail += " · providers: " + strings.Join(plan.Providers, ", ")
	}
	if len(plan.Checks) > 0 {
		plan.LabelTail += fmt.Sprintf(" · %d check(s) delegated to the reviewer", len(plan.Checks))
	}
	logs := []string{}
	want := true
	var flag bool
	if json.Unmarshal(p["include_context"], &flag) == nil && string(p["include_context"]) != "null" {
		want = flag
	}
	if want && files != nil {
		plan.JiraContext = files.ReadJiraMD()
		brief := ""
		for _, name := range files.ListStepMDs() {
			body := files.ReadNamed(name)
			if body == nil {
				continue
			}
			if len(brief)+len(*body) > WorkflowReviewContextCap {
				brief += "\n\n[remaining step files omitted — context cap reached; they are in the run context directory]\n"
				break
			}
			brief += "\n\n### " + name + "\n\n" + *body
		}
		if strings.TrimSpace(brief) != "" {
			text := "These steps ran BEFORE this review, in this workflow, over this same change. Treat them as established fact about the system — not as claims to re-verify from the diff. In particular: behavior they record as existing, documented or intentional was NOT introduced by this change, and impact they already assessed is not yours to re-litigate. Use them so you do not reconstruct the system from hunks alone." + brief
			plan.RunContext = &text
		}
	}
	if plan.JiraContext != nil || plan.RunContext != nil {
		ticket, steps, n := "", "", 0
		if plan.JiraContext != nil {
			ticket = "ticket + "
			n += len(*plan.JiraContext)
		}
		if plan.RunContext != nil {
			steps = "step briefs, "
			n += len(*plan.RunContext)
		}
		logs = append(logs, fmt.Sprintf("review_run: reviewers given prior run context (%s%s%d chars)", ticket, steps, n))
	}
	return plan, logs
}
