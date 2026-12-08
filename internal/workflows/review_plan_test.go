package workflows

import (
	"encoding/json"
	"otto/internal/review"
	"strings"
	"testing"
)

func TestSourceWorkflowReviewModeUsesPersistedRunBeforeNode(t *testing.T) {
	mode, source := ResolveWorkflowReviewMode(json.RawMessage(`{"review_mode":"orchestrator"}`), json.RawMessage(`{"mode":"fan_out"}`))
	if mode == nil || *mode != review.Orchestrator || source != "run override" {
		t.Fatal(mode, source)
	}
	mode, source = ResolveWorkflowReviewMode(json.RawMessage(`{"review_mode":"wrong"}`), json.RawMessage(`{"mode":"fan_out"}`))
	if mode == nil || *mode != review.FanOut || source != "node" {
		t.Fatal(mode, source)
	}
	mode, _ = ResolveWorkflowReviewMode(json.RawMessage(`{}`), json.RawMessage(`{"mode":true}`))
	if mode != nil {
		t.Fatal(mode)
	}
}
func TestSourceWorkflowReviewChecksDelegateActualCommands(t *testing.T) {
	checks := ParseWorkflowReviewChecks(json.RawMessage(`[" go test ./... ",null,{"cmd":" npm test ","name":" UI "},{"cmd":" "},"",{"cmd":"lint"}]`))
	if len(checks) != 3 || checks[0] != (WorkflowReviewCheck{"check 1", "go test ./..."}) || checks[1] != (WorkflowReviewCheck{"UI", "npm test"}) || checks[2] != (WorkflowReviewCheck{"lint", "lint"}) {
		t.Fatal(checks)
	}
	agent := WorkflowChecksReviewAgent("codex", checks)
	if agent.Name != review.ChecksReviewerName || agent.Provider != "codex" || len(agent.Providers) != 1 || agent.Providers[0] != "codex" || agent.Model != "" || agent.Skill != "" {
		t.Fatal(agent)
	}
	for _, needle := range []string{"RUN EACH command", `"severity":"bug"`, "Do NOT output anything for a command that passes", "- check 1: go test ./...", "- UI: npm test", "- lint"} {
		if !strings.Contains(agent.Prompt, needle) {
			t.Fatal(needle, agent.Prompt)
		}
	}
}
func TestSourceWorkflowReviewCoverageUsesActualCore(t *testing.T) {
	fallback := true
	row := review.Review{Agents: []review.AgentState{{Status: "done"}}, SummaryFallback: &fallback}
	if WorkflowReviewCoverageComplete(row, false) || !WorkflowReviewCoverageComplete(row, true) {
		t.Fatal("fallback policy")
	}
	row.Agents[0].Status = "error"
	if WorkflowReviewCoverageComplete(row, true) {
		t.Fatal("failed reviewer")
	}
}

func TestSourceWorkflowReviewVacuousCoverageDoesNotCompleteRunningReview(t *testing.T) {
	coverage := WorkflowReviewCoverageComplete(review.Review{Agents: []review.AgentState{}}, false)
	if !coverage {
		t.Fatal("source all(empty agents) must be true")
	}
	verdict := ReviewVerdictFor("running", coverage, false, 100, 80, "main")
	if verdict.Complete || verdict.Passed || verdict.Reason != "review did not complete (status: running)" {
		t.Fatal(verdict)
	}
}
