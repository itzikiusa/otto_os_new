package swarm

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestSourceRecruiterSkillRankingAndCaps(t *testing.T) {
	skills := []string{}
	for i := 0; i < 60; i++ {
		skills = append(skills, fmt.Sprintf("skill-%02d", i))
	}
	if got := CapSkillsForRole(skills, "engineer", RecruiterSkillCap); len(got) != 40 {
		t.Fatal(len(got))
	}
	if got := CapSkillsForRole(skills[:10], "developer", RecruiterSkillCap); len(got) != 10 {
		t.Fatal(got)
	}
	input := []string{"deploy-ops", "review-guide", "code-review"}
	copyInput := append([]string{}, input...)
	got := CapSkillsForRole(input, "code review review", 10)
	if !reflect.DeepEqual(got, []string{"code-review", "review-guide", "deploy-ops"}) || !reflect.DeepEqual(input, copyInput) {
		t.Fatal(got, input)
	}
	if got = CapSkillsForRole(input, "unmatched", 0); len(got) != 0 || got == nil {
		t.Fatal(got)
	}
}
func TestSourcePlanExtractionSkipsDecoysButRecruiterDoesNot(t *testing.T) {
	reply := "See `fn x() {}` and sample {\"tasks\":\"n/a\"}.\n{\"tasks\":[{\"title\":\"A\"}],\"integer\":9007199254740993,\"float\":1.0}"
	raw := ExtractPlan(reply)
	if raw == nil || !PlanOK(reply) || !strings.Contains(string(raw), "9007199254740993") || !strings.Contains(string(raw), "1.0") {
		t.Fatal(string(raw))
	}
	if PlanOK("{} and nothing else") {
		t.Fatal("not a plan")
	}
	if !PlanOK("```json\n{\"a\":1}\n```\n{\"tasks\":[]}") {
		t.Fatal("fenced decoy shadows plan")
	}
	valid := `{"name":"Ada","title":"CTO","specialization":"x","soul_md":"y","scope_md":"z","skills":[{"name":"s","must_use":true,"why":"w"}],"suggested_provider":"claude"}`
	agent := ParseRecruited("prefix ```json\n" + valid + "\n``` tail")
	if agent == nil || agent.Title != "CTO" || len(agent.Skills) != 1 || !agent.Skills[0].MustUse || agent.ReportsToTitle != nil || agent.Avatar != "" {
		t.Fatal(agent)
	}
	if ParseRecruited("{} and "+valid) != nil {
		t.Fatal("recruiter incorrectly skips valid unrelated first JSON")
	}
	// The source first deserializes a full Value before from_value<Model>.
	// Unknown string values still require valid Unicode; duplicate known fields
	// have already collapsed to the last value by the typed conversion stage.
	duplicate := strings.Replace(valid, `"name":"Ada"`, `"name":"first","name":"Ada"`, 1)
	if a := ParseRecruited(duplicate); a == nil || a.Name != "Ada" {
		t.Fatal(a)
	}
	for _, bad := range []string{strings.Replace(valid, `"name":"Ada"`, `"name":null`, 1), strings.Replace(valid, `"name":"Ada"`, `"name":"Ada","unknown":"\ud800"`, 1), strings.Replace(valid, `"name":"Ada"`, `"name":"Ada","unknown":1e999`, 1), strings.Replace(valid, `"must_use":true`, `"must_use":null`, 1)} {
		if a := ParseRecruited(bad); a != nil {
			t.Fatal("invalid source model accepted", a)
		}
	}
}
func TestSourceDiscoveryPlannerAndRecruiterPromptContracts(t *testing.T) {
	p := DiscoveryPlannerPrompt("Discovery: Login", "## Brief\nstuff", nil, "")
	for _, v := range []string{"INVESTIGATION", "discovery before implementation", "NOT implementation work", "```json", "## Brief", "(no preset agents"} {
		if !strings.Contains(p, v) {
			t.Fatal(v, p)
		}
	}
	team := []PresetAgent{{Name: "Ada", Title: "Architect"}}
	p = PlannerPrompt("private project", "literal {PLAN_SCHEMA}", team, "component risks")
	if !strings.Contains(p, "- Architect (Ada)") || !strings.Contains(p, "Planning emphasis for this pass: component risks\n") || !strings.Contains(p, "literal {PLAN_SCHEMA}") {
		t.Fatal(p)
	}
	p = RecruiterPrompt("CTO", "Team", "Mission", []string{"Engineer"}, []string{"review"}, []string{"codex"}, nil, nil)
	if !strings.Contains(p, "Existing roles in the org: Engineer") || !strings.Contains(p, "Available agent providers (CLIs) you may pick from: codex") || strings.Contains(p, "NAMING THEME:") {
		t.Fatal(p)
	}
	theme := "  footballers  "
	p = RecruiterPrompt("CTO", "Team", "Mission", nil, nil, nil, nil, &theme)
	if !strings.Contains(p, `drawn from "footballers"`) || !strings.Contains(p, "(none yet)") || !strings.Contains(p, "(no library skills installed)") {
		t.Fatal(p)
	}
	p = PlannerSummarizerPrompt("Project", "Goal", team, []string{"  first  ", "\nsecond\n"})
	if !strings.Contains(p, "Below are 2 candidate plans") || !strings.Contains(p, "\n--- Candidate plan 1 ---\nfirst\n") || !strings.Contains(p, "\n--- Candidate plan 2 ---\nsecond\n") {
		t.Fatal(p)
	}
	angles := PlannerAngles()
	angles[0] = "changed"
	if PlannerAngles()[0] == "changed" {
		t.Fatal("mutable source constant")
	}
}
func TestSourceRecruiterTypedValueRoundtripDefaults(t *testing.T) {
	a := ParseRecruited(`{"name":"A","title":"T","specialization":"S","soul_md":"M","scope_md":"C","skills":[{"name":"n"}],"suggested_provider":"codex","suggested_schedule":null}`)
	if a == nil || a.SuggestedSchedule != nil || a.Skills[0].Why != "" || a.Skills[0].MustUse {
		t.Fatal(a)
	}
	raw, e := json.Marshal(a)
	if e != nil || !strings.Contains(string(raw), `"suggested_model":null`) || !strings.Contains(string(raw), `"avatar":""`) {
		t.Fatal(string(raw), e)
	}
}

func TestSourceRecruitedNestedStructSequenceFromValue(t *testing.T) {
	// serde_json::from_value invokes each struct's sequence visitor, including
	// nested skills; the already-captured Value has no raw-field duplicates.
	agent := ParseRecruited("```json\n" + `["Ada","CTO",null,"x","y","z",[["s",true,"w"]],"claude"]` + "\n```")
	if agent == nil || agent.Name != "Ada" || len(agent.Skills) != 1 || agent.Skills[0].Name != "s" || !agent.Skills[0].MustUse || agent.Skills[0].Why != "w" {
		t.Fatal(agent)
	}
}
