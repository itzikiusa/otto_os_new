package product

import (
	"strings"
	"testing"
)

func wantPrompt(t *testing.T, p, s string) {
	t.Helper()
	if !strings.Contains(p, s) {
		t.Fatalf("missing %q in %q", s, p)
	}
}
func TestSourceOutputContractPublishesCompleteJSONAtomicallyLast(t *testing.T) {
	p := AugmentWithOutPath("base", "/tmp/result.json")
	wantPrompt(t, p, "sibling temporary file")
	wantPrompt(t, p, "atomically rename")
	wantPrompt(t, p, "LAST action")
}
func TestSourceBuildAnalysisPromptIncludesSkillBody(t *testing.T) {
	skill := "## Skill: Analyse stories\nBe thorough."
	p := BuildAnalysisPrompt(skill, "/tmp/ctx.md", nil)
	wantPrompt(t, p, skill)
}
func TestSourceBuildAnalysisPromptIncludesContextPathReference(t *testing.T) {
	path := "/tmp/otto-product-TEST-context.md"
	p := BuildAnalysisPrompt("skill body", path, nil)
	wantPrompt(t, p, path)
	wantPrompt(t, strings.ToLower(p), "read")
}
func TestSourceBuildAnalysisPromptIncludesOutputContractMarker(t *testing.T) {
	p := BuildAnalysisPrompt("skill body", "/tmp/ctx.md", nil)
	wantPrompt(t, p, "EXACTLY ONE")
	wantPrompt(t, p, "suggested_learnings")
	wantPrompt(t, p, "open_questions")
}
func TestSourceBuildAnalysisPromptIncludesPriorSummary(t *testing.T) {
	p := BuildAnalysisPrompt("skill", "/tmp/ctx.md", ptr("Previously we found X and Y."))
	wantPrompt(t, p, "Previously we found X and Y.")
}
func TestSourceBuildAnalysisPromptOmitsPriorSummaryWhenNone(t *testing.T) {
	if p := BuildAnalysisPrompt("skill", "/tmp/ctx.md", nil); strings.Contains(p, "Prior Analysis Summary") {
		t.Fatal("unexpected prior summary")
	}
}
func TestSourceAugmentWithOutPathAppendsWriteInstructionAndPath(t *testing.T) {
	p := AugmentWithOutPath(BuildAnalysisPrompt("skill body", "/tmp/otto-product-X-context.md", nil), "/tmp/otto-product-X-0.json")
	wantPrompt(t, p, "/tmp/otto-product-X-context.md")
	wantPrompt(t, p, "/tmp/otto-product-X-0.json")
	wantPrompt(t, strings.ToLower(p), "write")
	wantPrompt(t, p, "JSON")
}
func TestSourceBuildSummarizerPromptIncludesConsolidateDedupeAndQuestions(t *testing.T) {
	p := BuildSummarizerPrompt("synth skill", "Login Story", []LensFindings{{"PO Overview", "claude", `{"summary":"a","open_questions":[{"text":"q1"}]}`}, {"Architecture", "codex", `{"summary":"b","risks":["r1"]}`}})
	wantPrompt(t, strings.ToLower(p), "consolidate")
	wantPrompt(t, strings.ToUpper(p), "DEDUPE")
	wantPrompt(t, strings.ToLower(p), "conflict")
	wantPrompt(t, p, `"questions"`)
	wantPrompt(t, p, "conflict_notes")
	wantPrompt(t, p, "Lens PO Overview (claude)")
	wantPrompt(t, p, "Lens Architecture (codex)")
	wantPrompt(t, p, `{"summary":"a","open_questions":[{"text":"q1"}]}`)
	wantPrompt(t, p, "Login Story")
}
func TestSourceBuildRewritePromptIncludesWriterSkill(t *testing.T) {
	skill := "## Jira Story Writer\nWrite excellent stories."
	wantPrompt(t, BuildRewritePrompt(skill, "/tmp/ctx-rewrite.md"), skill)
}
func TestSourceBuildRewritePromptIncludesContext(t *testing.T) {
	path := "/tmp/otto-product-rewrite-TEST-context.md"
	p := BuildRewritePrompt("skill", path)
	wantPrompt(t, p, path)
	wantPrompt(t, strings.ToLower(p), "read")
}
func TestSourceBuildRewritePromptIncludesContract(t *testing.T) {
	p := BuildRewritePrompt("skill", "/tmp/ctx.md")
	wantPrompt(t, p, "body_markdown")
	wantPrompt(t, p, "EXACTLY ONE")
	wantPrompt(t, p, "change_notes")
}
func TestSourceBuildTestsPromptIncludesSkillVerbatim(t *testing.T) {
	skill := "## Story Test Cases\nDraft readable test cases. Happy path plus validations and error coverage."
	wantPrompt(t, BuildTestsPrompt(skill, "/tmp/ctx-tests.md"), skill)
}
func TestSourceBuildTestsPromptSkillMentionsCoverage(t *testing.T) {
	p := BuildTestsPrompt("Cover happy path plus meaningful validations and realistic errors. Not over-defensive.", "/tmp/ctx.md")
	wantPrompt(t, p, "happy")
	if !strings.Contains(p, "validation") && !strings.Contains(p, "error") {
		t.Fatal("missing validation/error coverage")
	}
}
func TestSourceBuildTestsPromptIncludesContext(t *testing.T) {
	path := "/tmp/otto-product-tests-TEST-context.md"
	p := BuildTestsPrompt("skill", path)
	wantPrompt(t, p, path)
	wantPrompt(t, strings.ToLower(p), "read")
}
func TestSourceBuildPlanPromptIncludesContext(t *testing.T) {
	path := "/tmp/otto-product-plan-TEST-context.md"
	p := BuildPlanPrompt("skill", path)
	wantPrompt(t, p, path)
	wantPrompt(t, strings.ToLower(p), "read")
}
func TestSourceBuildPlanPromptIncludesContract(t *testing.T) {
	p := BuildPlanPrompt("skill body", "/tmp/ctx.md")
	wantPrompt(t, p, "plan_markdown")
	wantPrompt(t, p, "EXACTLY ONE")
	wantPrompt(t, p, "- [ ]")
}
func TestSourceBuildPlanSummarizerIncludesCandidatesAndContract(t *testing.T) {
	p := BuildPlanSummarizerPrompt("synth skill", "Login Story", "/tmp/ctx.md", []PlanCandidate{{"claude", "### Task 1: A\n- [ ] do a"}, {"codex", "### Task 1: B\n- [ ] do b"}})
	wantPrompt(t, strings.ToLower(p), "consolidate")
	wantPrompt(t, p, "plan_markdown")
	wantPrompt(t, p, "EXACTLY ONE")
	wantPrompt(t, p, "Plan (claude)")
	wantPrompt(t, p, "Plan (codex)")
	wantPrompt(t, p, "- [ ] do a")
	wantPrompt(t, p, "Login Story")
	wantPrompt(t, p, "/tmp/ctx.md")
}
func TestSourceAutonomyDirectiveInstructsNoQuestionsAndAssumptions(t *testing.T) {
	wantPrompt(t, strings.ToUpper(PlanAutonomyDirective), "UNATTENDED")
	wantPrompt(t, strings.ToLower(PlanAutonomyDirective), "do not ask")
	wantPrompt(t, strings.ToLower(PlanAutonomyDirective), "assumption")
}
func TestSourceBuildTestsPromptIncludesContract(t *testing.T) {
	p := BuildTestsPrompt("skill body", "/tmp/ctx.md")
	wantPrompt(t, p, "testcases")
	wantPrompt(t, p, "EXACTLY ONE")
	wantPrompt(t, p, "happy|validation|error|edge")
}
