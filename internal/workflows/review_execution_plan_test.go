package workflows

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestWorkflowReviewExecutionPlanSourceDefaultsAndSelection(t *testing.T) {
	plan, logs := BuildWorkflowReviewPlan(json.RawMessage(`{}`), json.RawMessage(`{}`), nil, "codex")
	if plan.Threshold != 80 || !plan.Await || plan.TimeoutSeconds != 18000 || plan.ConfigOverride != nil || plan.IterationLabel != "Review" || len(logs) != 0 {
		t.Fatal(plan, logs)
	}
	plan, _ = BuildWorkflowReviewPlan(json.RawMessage(`{"threshold":18446744073709551615,"timeout_s":0,"await":false,"providers":" claude, codex ","lenses":["foo","bar"],"skills":["bar","baz"],"goals":[],"checks":null}`), json.RawMessage(`{"_iteration":2,"goals":["upstream"],"checks":["must not inherit"]}`), nil, "codex")
	if plan.Threshold != -1 || plan.Await || plan.TimeoutSeconds != 60 || strings.Join(plan.Lenses, ",") != "foo,bar,baz" || strings.Join(plan.Providers, ",") != "claude,codex" || len(plan.Goals) != 0 || len(plan.Checks) != 0 || plan.IterationLabel != "Review #2" || plan.ConfigOverride == nil {
		t.Fatal(plan)
	}
	plan, _ = BuildWorkflowReviewPlan(json.RawMessage(`{"reviewers":[{"lens":"correctness","providers":["claude"],"model":"m"}],"summarizer":{"provider":"codex","model":"s"},"checks":[" go test ./... "]}`), json.RawMessage(`{}`), nil, "codex")
	if plan.ConfigOverride == nil || len(plan.ConfigOverride.Agents) != 2 || plan.ConfigOverride.Agents[0].Model != "m" || plan.ConfigOverride.Agents[1].Name != "Required checks" || plan.ConfigOverride.Summarizer.Provider != "codex" || plan.ConfigOverride.Summarizer.Model != "s" {
		t.Fatal(plan.ConfigOverride)
	}
}
func TestWorkflowReviewExecutionPlanReadsActualPriorFilesAndOptsOut(t *testing.T) {
	files := CreateRunContext(t.TempDir(), "run")
	if !files.WriteNamed("jira-ABC.md", "ticket") || !files.WriteNamed("step-01-first.md", "established fact") {
		t.Fatal("fixture write")
	}
	plan, logs := BuildWorkflowReviewPlan(json.RawMessage(`{}`), json.RawMessage(`{}`), files, "codex")
	if plan.JiraContext == nil || *plan.JiraContext != "ticket" || plan.RunContext == nil || !strings.Contains(*plan.RunContext, "established fact") || len(logs) != 1 {
		t.Fatal(plan, logs)
	}
	plan, logs = BuildWorkflowReviewPlan(json.RawMessage(`{"include_context":false}`), json.RawMessage(`{}`), files, "codex")
	if plan.JiraContext != nil || plan.RunContext != nil || len(logs) != 0 {
		t.Fatal(plan, logs)
	}
}
