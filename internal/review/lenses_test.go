package review

import (
	"os"
	"otto/internal/contextengine"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSourceLensPromptCases(t *testing.T) {
	for _, skill := range []string{"", "   "} {
		if got := ComposeReviewLensPrompt("grill", skill, "DO REVIEW"); got != "DO REVIEW" {
			t.Fatal(got)
		}
	}
	out := ComposeReviewLensPrompt("correctness-review", "METHOD BODY", "AGENT TASK")
	for _, s := range []string{"correctness-review", "Do not search for", "different", "Invoking `correctness-review`", "\n\n---\n\n"} {
		if !strings.Contains(out, s) {
			t.Fatalf("missing %q: %s", s, out)
		}
	}
	if strings.Index(out, "METHOD BODY") >= strings.Index(out, "AGENT TASK") {
		t.Fatal(out)
	}
	out = ComposeReviewLensPrompt("", "METHOD", "TASK")
	if !strings.Contains(out, "Do not search for") || !strings.Contains(out, "METHOD") || !strings.Contains(out, "TASK") {
		t.Fatal(out)
	}
}
func TestSourceExpansionModesAndModels(t *testing.T) {
	lib := contextengine.NewLibrary(t.TempDir())
	cfg := DefaultConfig("claude")
	cfg.Agents = []AgentConfig{{Name: "Alpha lens", Provider: "claude", Providers: []string{"claude", "codex"}}, {Name: "Beta lens", Providers: []string{"claude", "codex"}, Model: "gpt-5"}, {Name: "Test lens", Provider: "claude"}}
	runs := ExpandAgentRuns(cfg, Orchestrator, lib, "")
	if len(runs) != 2 {
		t.Fatal(runs)
	}
	for i, p := range []string{"claude", "codex"} {
		r := runs[i]
		if r.Provider != p || r.Model != "gpt-5" || r.Lens != "" || r.PromptLens != "" || r.DisplayName != p+" · orchestrator (3 lenses)" || !reflect.DeepEqual(r.LensSlugs(), []string{"alpha-lens", "beta-lens", "test-lens"}) {
			t.Fatal(r)
		}
	}
	runs = ExpandAgentRuns(cfg, FanOut, lib, "")
	if len(runs) != 5 || runs[0].DisplayName != "Alpha lens · claude" || runs[1].Provider != "codex" || runs[0].Lens != "Alpha lens" || len(runs[0].Lenses) != 0 {
		t.Fatal(runs)
	}
	cfg.Agents = []AgentConfig{{Name: "Required checks", Provider: "codex"}, {Name: "💡", Provider: "codex"}, {Name: "a", Providers: []string{"x", "x"}}}
	runs = ExpandAgentRuns(cfg, Orchestrator, lib, "")
	if runs[0].Lenses[0].ReadOnly || runs[0].Lenses[1].Slug != "lens1" || len(runs) != 2 {
		t.Fatal(runs)
	}
	if !reflect.DeepEqual(EffectiveProviders(AgentConfig{}), []string{""}) || LensOf(AgentConfig{Skill: " lens "}) != " lens " {
		t.Fatal("source original strings lost")
	}
	if SlugSkillName(" Ünicode / Foo__BAR ") != "nicode-foo-bar" || SanitizeLensSlug(strings.Repeat("a", 80)) != strings.Repeat("a", 40) {
		t.Fatal("slug")
	}
}
func TestSourceOrchestratorPromptCases(t *testing.T) {
	lenses := []OrchestratorLens{{Name: "Alpha", Slug: "alpha", Instructions: " alpha task ", ReadOnly: true}, {Name: "Beta", Slug: "beta", SkillText: " INLINE METHOD ", ReadOnly: true}, {Name: "Required checks", Slug: "checks", Instructions: "cargo check", ReadOnly: false}}
	path := func(s string) string { return "/tmp/otto-review-R1-0-" + s + ".json" }
	out := ComposeOrchestratorPrompt(lenses, "claude", path, "/tmp/otto-review-R1-0.json")
	for _, s := range []string{"MULTI-LENS CODE REVIEW", "LAST thing", "/tmp/otto-review-R1-0.json", "--- lens 1: Alpha (alpha) ---", "use the `alpha` skill (registered via --add-dir)", "INLINE METHOD", "/tmp/otto-review-R1-0-beta.json", "you MAY run", "cargo check", "{path,line,severity,body,lens:\"<lens-slug>\"}"} {
		if !strings.Contains(out, s) {
			t.Fatalf("missing %q: %s", s, out)
		}
	}
	if strings.Contains(ComposeOrchestratorPrompt(lenses, "codex", path, "out"), "registered via") {
		t.Fatal("claude-specific lookup leaked")
	}
}
func TestSkillInlinePrecedenceReferencesAndPrivateHome(t *testing.T) {
	root := t.TempDir()
	lib := contextengine.NewLibrary(filepath.Join(root, "library"))
	home := filepath.Join(root, "home")
	put := func(p, s string) {
		t.Helper()
		if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(p, []byte(s), 0600); e != nil {
			t.Fatal(e)
		}
	}
	md := filepath.Join(lib.Root, "skills", "private-review", "SKILL.md")
	put(md, "LIB BODY")
	put(filepath.Join(filepath.Dir(md), "references", "z.md"), "Z")
	put(filepath.Join(filepath.Dir(md), "references", "a.md"), "A")
	put(filepath.Join(filepath.Dir(md), "references", "ignored.MD"), "BAD")
	put(filepath.Join(home, ".claude", "skills", "private-review", "SKILL.md"), "HOME BODY")
	got := ResolveSkillInline(lib, "private-review", home)
	if !strings.Contains(got, "LIB BODY") || strings.Contains(got, "HOME BODY") || strings.Contains(got, "BAD") || strings.Index(got, "# Reference: a.md") > strings.Index(got, "# Reference: z.md") {
		t.Fatal(got)
	}
	put(filepath.Join(home, ".claude", "skills", "home-review", "SKILL.md"), "HOME ONLY")
	put(filepath.Join(home, ".claude", "skills", "home-review", "references", "x.md"), "NOT INLINE")
	if got := ResolveSkillInline(lib, "home-review", home); got != "HOME ONLY" {
		t.Fatal(got)
	}
	for _, n := range []string{"", "..", "../home-review", "a\\b", "a\x00b"} {
		if got := ResolveSkillInline(lib, n, home); got != "" {
			t.Fatal(n, got)
		}
	}
	if ResolveSkillInline(lib, "otto-design-2d", home) == "" {
		t.Fatal("bundled fallback missing")
	}
}
func TestWorkflowReviewConfigDefaultsAndRichFields(t *testing.T) {
	c := WorkflowReviewConfig("codex", nil, nil)
	if c.Agents[0].Provider != "codex" || c.Summarizer.Provider != "claude" {
		t.Fatal(c)
	}
	c = WorkflowReviewConfig("codex", []string{"agy", "claude"}, []string{"test_review"})
	if len(c.Agents) != 1 || c.Agents[0].Name != "Test review" || c.Agents[0].Skill != "test_review" || len(c.Agents[0].Providers) != 2 {
		t.Fatal(c)
	}
	c = WorkflowReviewConfigFromJSON("codex", []any{map[string]any{"lens": nil, "skill": "ignored"}, map[string]any{"lens": "test-review", "providers": []any{3, "agy", "agy"}, "model": " m ", "instructions": " task "}}, map[string]any{"provider": "agy", "model": "", "instructions": " summarize "})
	if len(c.Agents) != 1 || c.Agents[0].Provider != "agy" || len(c.Agents[0].Providers) != 2 || c.Agents[0].Model != " m " || !strings.HasSuffix(c.Agents[0].Prompt, "instructions ---\ntask") || c.Summarizer.Provider != "agy" || !strings.HasSuffix(c.Summarizer.Prompt, "guidance ---\nsummarize") {
		t.Fatal(c)
	}
	if TitleCaseLens("ß-test__review") != "SS test  review" {
		t.Fatal(TitleCaseLens("ß-test__review"))
	}
}
