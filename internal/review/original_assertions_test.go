package review

import (
	"context"
	"strings"
	"testing"
)

func TestSourceOriginalOrchestratorAssertions(t *testing.T) {
	cfg := DefaultConfig("claude")
	cfg.Agents = []AgentConfig{{Name: "Alpha lens", Provider: "claude", Prompt: "Alpha lens instructions"}, {Name: "Beta lens", Provider: "claude", Prompt: "Beta lens instructions"}}
	runs := ExpandAgentRuns(cfg, Orchestrator, nil, "")
	path := func(s string) string { return "/tmp/otto-review-R1-0-" + s + ".json" }
	compose := func(p string) string {
		return ComposeOrchestratorPrompt(runs[0].Lenses, p, path, "/tmp/otto-review-R1-0.json")
	}
	out := compose("claude")
	if !strings.HasPrefix(out, "MULTI-LENS CODE REVIEW") {
		t.Fatal(out)
	}
	for _, s := range []string{"ORCHESTRATOR for provider claude", "--- lens 1: Alpha lens (alpha-lens) ---", "--- lens 2: Beta lens (beta-lens) ---", "/tmp/otto-review-R1-0-alpha-lens.json", "/tmp/otto-review-R1-0-beta-lens.json", "/tmp/otto-review-R1-0.json", "LAST thing you do", "use the `alpha-lens` skill (registered via --add-dir)", "Beta lens instructions"} {
		if !strings.Contains(out, s) {
			t.Fatal(s, out)
		}
	}
	if strings.Contains(compose("codex"), "--add-dir") || !strings.Contains(compose("codex"), "Beta lens instructions") {
		t.Fatal(compose("codex"))
	}
	resolved := ComposeOrchestratorPrompt([]OrchestratorLens{{Name: "Alpha lens", Slug: "alpha-lens", SkillText: "  ALPHA METHOD BODY  ", Instructions: "alpha instructions", ReadOnly: true}}, "claude", path, "/tmp/otto-review-R1-0.json")
	if !strings.Contains(resolved, "ALPHA METHOD BODY") || strings.Contains(resolved, "registered via --add-dir") || !strings.Contains(resolved, "alpha instructions") {
		t.Fatal(resolved)
	}
	cfg.Agents[1].Name = ChecksReviewerName
	runs = ExpandAgentRuns(cfg, Orchestrator, nil, "")
	if !runs[0].Lenses[0].ReadOnly || runs[0].Lenses[1].ReadOnly {
		t.Fatal(runs)
	}
	out = ComposeOrchestratorPrompt(runs[0].Lenses, "claude", path, "out")
	if strings.Count(out, "you MAY run the listed check commands") != 1 {
		t.Fatal(out)
	}
	for _, c := range []struct {
		base uint64
		n    int
		want uint64
	}{{600, 6, 1800}, {600, 5, 1800}, {600, 1, 600}, {600, 0, 600}, {18000, 8, 18000}} {
		if got := OrchestratorBudgetSeconds(c.base, c.n); got != c.want {
			t.Fatal(c, got)
		}
	}
}
func TestSourceOriginalAtomicAgentSessionAssertions(t *testing.T) {
	r, _ := reviewRepo(t)
	ctx := context.Background()
	v := newReview(t, r)
	must(t, r.SetAgents(ctx, v.ID, []AgentState{stateAgent("a", "pending"), stateAgent("b", "pending")}))
	a := stateAgent("a", "running")
	a.SessionID = ptr("s0")
	b := stateAgent("b", "running")
	b.SessionID = ptr("s1")
	must(t, r.SetAgentAt(ctx, v.ID, 0, a))
	must(t, r.SetAgentAt(ctx, v.ID, 1, b))
	must(t, r.SetAgentAt(ctx, v.ID, 0, a))
	full, e := r.GetReview(ctx, v.ID)
	must(t, e)
	if len(full.Agents) != 2 || full.Agents[0].Status != "running" || full.Agents[0].SessionID == nil || *full.Agents[0].SessionID != "s0" || full.Agents[1].Status != "running" || full.Agents[1].SessionID == nil || *full.Agents[1].SessionID != "s1" {
		t.Fatal(full)
	}
	status, agents, e := r.ReviewAgents(ctx, v.ID)
	must(t, e)
	if status != full.Status || len(agents) != 2 || agents[1].SessionID == nil || *agents[1].SessionID != "s1" {
		t.Fatal(status, agents)
	}
	if _, _, e := r.ReviewAgents(ctx, "missing"); e == nil {
		t.Fatal("missing review")
	}
}
