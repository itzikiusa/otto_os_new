package vaultdocs

import (
	"otto/internal/core"
	"testing"
)

func TestSourcePreparedRunPreservesModelsProviderFallbackAndSkillCaps(t *testing.T) {
	blank := " "
	model := " x "
	focus := " focus "
	target := " /docs/api/ "
	req := RunRequest{Prompt: " p ", TargetDir: &target, Agents: []AgentRequest{{Provider: " ", Model: &blank}, {Provider: " custom ", Model: &model}}, Skills: []string{" one ", "one", "é", "../bad", "two", "three", "four", "five"}, Review: &ReviewRequest{MaxIterations: 3, Reviewers: []ReviewerRequest{{Provider: " ", Skill: " vault-api-review ", Focus: &focus, Model: &model}}}}
	run, writers, sum, skills, e := prepareRun("ws", 42, req, "codex")
	if e != nil {
		t.Fatal(e)
	}
	if run.Prompt != " p " || run.TargetDir != "docs/api" || run.State != "running" || run.Kind != "docs" || run.ID == "" || run.StartedAt == "" || len(writers) != 2 || writers[0].provider != "codex" || writers[0].model != nil || writers[1].provider != "custom" || writers[1].model == nil || *writers[1].model != " x " || sum.provider != "codex" || run.Agents[0].Name != "writer-1 · codex" || run.Summarizer.State != "pending" {
		t.Fatal(run, writers, sum)
	}
	if len(skills) != 4 || skills[0] != "one" || skills[1] != "two" || skills[3] != "four" || run.Review.State != "pending" || run.Review.Reviewers[0].Skill != "vault-api-review" || *run.Review.Reviewers[0].Focus != "focus" {
		t.Fatal(skills, run.Review)
	}
	model = "mutated"
	if *run.Agents[1].Model != " x " {
		t.Fatal("request model aliased")
	}
}
func TestSourcePreparedRunValidationAndSingleDefaults(t *testing.T) {
	for _, req := range []RunRequest{{Prompt: " ", Agents: []AgentRequest{{Provider: "x"}}}, {Prompt: "p"}, {Prompt: "p", Agents: make([]AgentRequest, 5)}, {Prompt: "p", Agents: []AgentRequest{{Provider: "x"}}, Review: &ReviewRequest{MaxIterations: 3}}, {Prompt: "p", Agents: []AgentRequest{{Provider: "x"}}, TargetDir: strptr("../bad")}} {
		if _, _, _, _, e := prepareRun("ws", 1, req, "claude"); !runErrorKind(e, core.Invalid) {
			t.Fatal(req, e)
		}
	}
	run, _, _, skills, e := prepareRun("ws", 1, RunRequest{Prompt: "p", Agents: []AgentRequest{{Provider: "x"}}}, "claude")
	if e != nil || run.Summarizer.State != "skipped" || run.Review.State != "skipped" || run.Review.MaxIterations != 3 || len(skills) != 0 {
		t.Fatal(run, skills, e)
	}
}
