package automation

import (
	"strings"
	"testing"
)

func TestGoalSourceExecutorPromptRequiresExplicitCommitPermission(t *testing.T) {
	goal := GoalLoop{Definition: GoalLoopDefinition{Title: "Goal"}, Config: DefaultGoalLoopConfig()}
	prompt := goalExecutorPrompt(goal, goal.Config.Executors[0], "plan", "", "/tmp/result.json")
	if !strings.Contains(prompt, "Do not stage or commit") || strings.Contains(prompt, "git add -A") {
		t.Fatal(prompt)
	}
	goal.Config.AllowCommits = true
	prompt = goalExecutorPrompt(goal, goal.Config.Executors[0], "plan", "", "/tmp/result.json")
	if !strings.Contains(prompt, "Local commits are allowed") || strings.Contains(prompt, "git add -A") {
		t.Fatal(prompt)
	}
	goal.Config.Mode = "research"
	goal.Config.Executors[0].PromptExtra = "  focus preserved  "
	prompt = goalExecutorPrompt(goal, goal.Config.Executors[0], "plan", "context", "/tmp/result.json")
	for _, part := range []string{"Produce a findings.md report with cited evidence", "## Your focus\n  focus preserved  \n\n", "## Context so far\ncontext\n\n", "Writing the file is the LAST thing you do."} {
		if !strings.Contains(prompt, part) {
			t.Fatal(part, prompt)
		}
	}
}
func TestGoalSourceContextAndPlannerCarryPersistedEvidenceAndUnmetCriteria(t *testing.T) {
	loop := GoalLoop{Definition: GoalLoopDefinition{Title: "Keep state", Summary: "summary", Objectives: []string{"objective"}, AcceptanceCriteria: []AcceptanceCriterion{{ID: "one", Text: "A", Verify: "inspect"}}, Constraints: []string{"constraint"}, OutOfScope: []string{"outside"}}, Config: DefaultGoalLoopConfig(), Limits: DefaultGoalLoopLimits(), Ledger: GoalLoopLedger{NextAction: "next"}}
	loop.Config.SourceLinks = []string{"https://example.invalid/source"}
	loop.Config.Skills = []string{"skill"}
	text := goalContext(loop)
	for _, part := range []string{"# GOAL: Keep state\nsummary\n", "\n## Objectives\n- objective\n", "- [one] A — verify: inspect\n", "## Constraints\n- constraint", "## Out of scope\n- outside", "## Approved sources\nhttps://example.invalid/source", "report missing skills as blockers.", `"next_action":"next"`} {
		if !strings.Contains(text, part) {
			t.Fatal(part, text)
		}
	}
	prior := GoalLoopEvaluation{ProgressPct: 42, Verdict: "continue", Criteria: []EvalCriterion{{ID: "met", Met: true}, {ID: "unmet", Met: false}}, Feedback: "inspect more"}
	planner := goalPlannerPrompt(loop, "memory", &prior, 2)
	if !strings.Contains(planner, "This is iteration 2 of at most 5.\n") || !strings.Contains(planner, "unmet criteria: unmet\nfeedback: inspect more\n") || !strings.Contains(planner, "## Context so far (auxiliary memory)\nmemory\n") {
		t.Fatal(planner)
	}
}
func TestGoalSourceDigesterPromptExactBody(t *testing.T) {
	got := goalDigesterPrompt("before", "plan", []string{"a", "b"}, GoalLoopEvaluation{ProgressPct: 7, Verdict: "continue", Feedback: "more"})
	want := "Compress the running context plus this iteration into a concise summary (a few hundred words max): what is done, current state, what remains, key decisions, blockers. The git worktree is the source of truth; this is auxiliary memory.\n\n## Prior context\nbefore\n\n## This iteration plan\nplan\n\n## Executor results\na\nb\n\n## Evaluation\nprogress 7% · verdict continue · feedback: more\n\nReply with ONLY the updated summary text."
	if got != want {
		t.Fatal(got, want)
	}
}
