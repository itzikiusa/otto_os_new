package orchestrator

import (
	"strings"
	"testing"
)

func TestSourcePlannerProviderPrompt(t *testing.T) {
	ctx := Context{AvailableProviders: []string{"claude", "grok", "codex"}, DefaultProvider: " grok ", Sessions: []SessionContext{{ID: "s", Provider: "grok", Title: "a\n\"b", Status: "running"}}, Connections: []ConnectionContext{{ID: "c", Name: "db", Kind: "mysql"}}}
	prompt := BuildPlanPrompt("open grok session", ctx)
	for _, part := range []string{`"provider":"claude"|"grok"|"codex"`, `title="a\n\"b"`, `When the user does not name a specific agent CLI, use "grok"`, `name="db" kind=mysql`, `Instruction: open grok session`} {
		if !strings.Contains(prompt, part) {
			t.Fatalf("missing %q in %q", part, prompt)
		}
	}
	if got := BuildPlanPrompt("x", Context{}); !strings.Contains(got, `"claude"|"codex"|"agy"|"shell"`) || !strings.Contains(got, "Sessions:\n  (none)\nConnections:\n  (none)") {
		t.Fatal(got)
	}
	got := ctx.AllowedProviders()
	got[0] = "mutated"
	if ctx.AvailableProviders[0] != "claude" {
		t.Fatal("registry aliased")
	}
	if PlannerModel != "haiku" || PlannerNoProgress.Seconds() != 120 {
		t.Fatal("source planner settings")
	}
}
