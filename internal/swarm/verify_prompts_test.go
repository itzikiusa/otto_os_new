package swarm

import (
	"encoding/json"
	"otto/internal/swarmrepo"
	"strings"
	"testing"
)

func TestSourceVerificationPromptsRetainGroundTruthScrutinyAndAllFindings(t *testing.T) {
	metric, comparison, cmd := "wall-clock", "lt", "printf '{user-text}'"
	target, block := 120.0, 420.0
	goal := swarmrepo.SwarmGoal{Title: "{unexpanded title}", Description: "source requirement", Metric: &metric, Comparator: &comparison, TargetValue: &target, BlockValue: &block, VerifyCmd: &cmd}
	first := VerifyPrompt(goal, "integration/{branch}", 1)
	again := VerifyPrompt(goal, "integration/{branch}", 3)
	for _, required := range []string{"**{unexpanded title}**", "Metric: `wall-clock` — target lt 120 (block threshold: 420)", "printf '{user-text}'", "git diff integration/{branch}...HEAD", "Petty/stylistic nits", "7 min is a blocker", "\"target_met\": true|false"} {
		if !strings.Contains(first, required) {
			t.Fatal(required, first)
		}
	}
	if strings.Contains(first, "A PRIOR pass") || !strings.Contains(again, "attempt #3") || !strings.Contains(again, "re-read the full diff") {
		t.Fatal(first, again)
	}
	verdict := Verdict{Summary: "leader {summary}", Findings: []json.RawMessage{json.RawMessage(`{"title":"first","detail":"bad","file":"src/a:2","fix":"repair"}`), json.RawMessage(`{"title":false,"detail":"second","fix":"real change"}`)}}
	fix := FixPrompt(goal, verdict)
	for _, required := range []string{"leader {summary}", "1. first — bad (src/a:2)\n   fix: repair", "2.  — second \n   fix: real change", "COMMIT in this worktree", "{\"done\": true, \"summary\": \"what you changed\"}"} {
		if !strings.Contains(fix, required) {
			t.Fatal(required, fix)
		}
	}
}
