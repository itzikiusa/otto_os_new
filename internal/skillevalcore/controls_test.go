package skillevalcore

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"otto/internal/skillmodel"
)

func TestMergeKeepsFirstLocationAndUpgradesSeverityAndMissingSuggestion(t *testing.T) {
	first, second := "a:1", "b:2"
	f := []skillmodel.EvalFinding{{Severity: "info", Issue: "  İSSUE\n MANY words  ", Suggestion: " ", Location: &first}}
	MergeFindings(&f, []skillmodel.EvalFinding{{Severity: "FAIL", Issue: "i\u0307ssue many   words", Suggestion: " raw fix ", Location: &second}})
	if len(f) != 1 || f[0].Severity != "FAIL" || f[0].Suggestion != " raw fix " || *f[0].Location != "a:1" {
		t.Fatal(f)
	}
	if FindingKey(skillmodel.EvalFinding{Issue: strings.Repeat("界", 81)}) != strings.Repeat("界", 80) {
		t.Fatal("finding key byte truncation")
	}
	MergeFindings(&f, []skillmodel.EvalFinding{{Severity: "critical", Issue: "i\u0307ssue many words", Suggestion: "replacement"}})
	if f[0].Severity != "FAIL" || f[0].Suggestion != " raw fix " {
		t.Fatal("equal rank overwrote source first value", f)
	}
}

func TestPromptsPreserveLabelsCapsAndDefaultConfig(t *testing.T) {
	f := []DimensionFinding{{Validation: "performance", Finding: skillmodel.EvalFinding{Severity: "warn", Issue: "quadratic scan", Suggestion: "index the rows"}}, {Validation: "security", Finding: skillmodel.EvalFinding{Severity: "fail", Issue: "missing permission check", Suggestion: "check ownership"}}}
	p := BuildImproverPrompt("task", nil, f, "/tmp/unused")
	// These are the original output test's two prompt obligations only; actual
	// completion-order collection remains the runtime owner's separate case.
	if !strings.Contains(p, "[performance] (warn) quadratic scan") {
		t.Fatal(p)
	}
	if !strings.Contains(p, "[security] (fail) missing permission check") {
		t.Fatal(p)
	}
	diff := strings.Repeat("界", 6001)
	p = BuildValidationPrompt("dim", "criteria", "/tmp/out", &diff)
	if !strings.Contains(p, strings.Repeat("界", 6000)+"\n[… diff truncated …]") || strings.Contains(p, strings.Repeat("界", 6001)) {
		t.Fatal("source scalar diff cap")
	}
	if !strings.Contains(BuildValidationPrompt("dim", "criteria", "/tmp/out", nil), "Inspect the implemented code (use `git diff` / `git status` and read the changed files).") {
		t.Fatal("missing fallback")
	}
	p = BuildImplPrompt("x", "body {task}", "task", "/tmp/out")
	if !strings.Contains(p, "body {task}") || !strings.HasSuffix(p, "Writing that summary file is the LAST thing you do.") {
		t.Fatal("prompt body interpolated twice", p)
	}
	c := DefaultSkillEvalConfig("fixture")
	names := []string{}
	for _, v := range c.Validations {
		names = append(names, v.Name)
		if !reflect.DeepEqual(v.Providers, []string{"fixture"}) || v.Model != "" || v.Criteria == "" {
			t.Fatal(v)
		}
	}
	if !reflect.DeepEqual(names, []string{"logging", "documentation", "properties-config", "variable-naming", "type-naming"}) || c.Iterations != 2 || c.ValidatorPasses != 1 || c.PromoteMinScore != 80 || !c.RequireProofPass || c.Weights != skillmodel.DefaultScoreWeights() || c.Improver.Provider != "fixture" || c.Improver.Model != "" || c.DefaultTestCmd != "" || c.DefaultLintCmd != "" {
		t.Fatal(c)
	}
}

func TestBestEffortInstallAndSummaryExactOutput(t *testing.T) {
	dir := t.TempDir()
	InstallSkill(dir, "name", "body")
	if raw, e := os.ReadFile(filepath.Join(dir, ".claude", "skills", "name", "SKILL.md")); e != nil || string(raw) != "body" {
		t.Fatal(string(raw), e)
	}
	if got := SummarizeImpl(` {"summary":"` + strings.Repeat("界", 401) + `"} `); got != strings.Repeat("界", 400) {
		t.Fatal("summary scalar cap")
	}
	if SummarizeImpl(" \n") != "implementation completed" || SummarizeImpl(`{"summary":null}`) != `{"summary":null}` {
		t.Fatal("source summary fallback")
	}
	if got := BuildSummary("x", []HistoryEntry{{1, "", 80}, {2, "", 90}}, 2, 90); got != "Evaluated skill 'x' across 2 iterations. iter 1: 80, iter 2: 90. Best: iteration 2 (score 90). Improvement of +10 over the baseline." {
		t.Fatal(got)
	}
	if got := BuildSummary("x", []HistoryEntry{{1, "", 80}}, 1, 80); got != "Evaluated skill 'x' across 1 iteration. iter 1: 80. Best: iteration 1 (score 80)." {
		t.Fatal(got)
	}
	if SimpleDiff("a\r\n", "a\n") != "" || SimpleDiff("a\n", "a") != "" {
		t.Fatal("Rust lines behavior")
	}
	if got := UnifiedDiff("", "x\n", 0); got != "--- a/SKILL.md\n+++ b/SKILL.md\n@@ -1,0 +1,1 @@\n+x\n" {
		t.Fatal(got)
	}
}
