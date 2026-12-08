package product

import (
	"context"
	"testing"
)

func TestSourceProductFanoutCapsProvidersAndTotalAgents(t *testing.T) {
	if e := ValidateAnalysisFanout(nil); e != nil {
		t.Fatal(e)
	}
	ok := []AnalyzeAgentRequest{{Skill: "a", Providers: []string{"claude", "codex", "agy", "x"}}, {Skill: "b"}}
	if e := ValidateAnalysisFanout(ok); e != nil {
		t.Fatal(e)
	}
	wide := []AnalyzeAgentRequest{{Skill: "a", Providers: []string{"p1", "p2", "p3", "p4", "p5"}}}
	if e := ValidateAnalysisFanout(wide); e == nil {
		t.Fatal("wide")
	}
	many := make([]AnalyzeAgentRequest, 13)
	if e := ValidateAnalysisFanout(many); e == nil {
		t.Fatal("many")
	}
	if e := ValidateAnalysisFanout(many[:12]); e != nil {
		t.Fatal(e)
	}
}
func TestSourceProductStoryStartLockIsPerStory(t *testing.T) {
	g, e := analysisStartLocks.Lock(context.Background(), "story-a")
	if e != nil {
		t.Fatal(e)
	}
	defer g.Close()
	if extra, ok := analysisStartLocks.TryLock("story-a"); ok {
		extra.Close()
		t.Fatal("same story")
	}
	if other, ok := analysisStartLocks.TryLock("story-b"); !ok {
		t.Fatal("other story")
	} else {
		other.Close()
	}
}
func TestProductAnalysisSpecAndPlanProviderSourceQuirks(t *testing.T) {
	defaults := AnalysisSpecs(nil, "retired-custom")
	if len(defaults) != 3 || defaults[0].Skill != "po-story-overview" || defaults[0].Name != "PO Overview" || defaults[1].Name != "Architecture" || defaults[2].Name != "Clarifying Questions" || defaults[2].Provider != "retired-custom" {
		t.Fatal(defaults)
	}
	blanks := []AnalyzeAgentRequest{{Skill: "a", Providers: []string{" "}}}
	if e := ValidateAnalysisFanout(blanks); e != nil {
		t.Fatal(e)
	}
	if len(AnalysisSpecs(blanks, "claude")) != 0 {
		t.Fatal("allblank explicit providers mustnot fallback")
	}
	specs := AnalysisSpecs([]AnalyzeAgentRequest{{Skill: "a", Name: ptr(""), Providers: []string{" raw ", "raw", ""}}}, "claude")
	if len(specs) != 2 || specs[0].Name != "" || specs[0].Provider != " raw " {
		t.Fatal(specs)
	}
	providers, summary := PlanProviders([]string{" codex ", "codex", " "}, ptr("agy"), ptr(" custom "), "claude")
	if len(providers) != 2 || providers[0] != "codex" || providers[1] != "codex" || summary != "custom" {
		t.Fatal(providers, summary)
	}
	providers, summary = PlanProviders([]string{" "}, ptr(" "), ptr(" "), "claude")
	if len(providers) != 1 || providers[0] != "claude" || summary != "claude" {
		t.Fatal(providers, summary)
	}
}
