package automation

import (
	"encoding/json"
	"testing"
)

func TestGoalParseFindsBalancedObjectSourceCases(t *testing.T) {
	for _, text := range []string{"Here you go:\n```json\n{\"a\":1,\"b\":\"x\"}\n```\nthanks", `{"text":"a } b { c","n":2}`, `prefix {"x":{"y":1}} suffix`} {
		if _, ok := FindJSONObject(text); !ok {
			t.Fatal(text)
		}
	}
	for _, text := range []string{"no json here", "[1,2,3]"} {
		if _, ok := FindJSONObject(text); ok {
			t.Fatal(text)
		}
	}
	r := ParseExecutorResult(`Checked each {criterion}. Result: {"summary":"ok","changed_files":[]}`)
	if r == nil || r.Summary != "ok" {
		t.Fatal(r)
	}
}
func TestGoalParseEvaluationAndExecutorSourceRoundtrip(t *testing.T) {
	e := ParseEvaluation("```json\n{\"progress_pct\":80,\"verdict\":\"continue\",\"criteria\":[{\"id\":\"c1\",\"met\":true,\"evidence\":\"tests pass\"}],\"feedback\":\"do x\",\"rationale\":\"y\"}\n```")
	if e == nil || e.ProgressPct != 80 || e.Verdict != "continue" || len(e.Criteria) != 1 || !e.Criteria[0].Met {
		t.Fatal(e)
	}
	r := ParseExecutorResult(`{"summary":"did the thing","changed_files":["a.rs"],"blockers":[]}`)
	if r == nil || r.Summary != "did the thing" || len(r.ChangedFiles) != 1 || r.ChangedFiles[0] != "a.rs" || len(r.Blockers) != 0 {
		t.Fatal(r)
	}
}
func TestGoalParseFencedNotesDoNotHideVerdictExecutorReview(t *testing.T) {
	e := ParseEvaluation("```json\n{\"note\":\"example\"}\n```\n{\"progress_pct\":80,\"verdict\":\"continue\",\"criteria\":[],\"feedback\":\"f\",\"rationale\":\"r\"}")
	if e == nil || e.ProgressPct != 80 || e.Verdict != "continue" {
		t.Fatal(e)
	}
	r := ParseExecutorResult("```json\n{\"note\":\"x\"}\n```\n{\"summary\":\"did the thing\"}")
	if r == nil || r.Summary != "did the thing" {
		t.Fatal(r)
	}
	v := ParseReview("```json\n{\"note\":\"example\"}\n```\n{\"approved\":false,\"findings\":[\"the test was not run\"]}")
	if v == nil {
		t.Fatal("no review")
	}
	var obj map[string]json.RawMessage
	must(t, json.Unmarshal(v, &obj))
	if string(obj["approved"]) != "false" || string(obj["findings"]) != `["the test was not run"]` {
		t.Fatal(string(v))
	}
	if ParseReview("```json\n{\"approved\":true}\n```") != nil {
		t.Fatal("missing findings accepted")
	}
}
func TestGoalParseAllFencesHavePriorityAndValueDuplicateCollapse(t *testing.T) {
	// Source visits every json fence before any balanced object in prose.
	e := ParseEvaluation("{\"progress_pct\":1,\"verdict\":\"continue\"}\n```json\n{\"note\":1}\n```\n```json\n{\"progress_pct\":2,\"verdict\":\"blocked\"}\n```")
	if e == nil || e.ProgressPct != 2 {
		t.Fatal(e)
	}
	e = ParseEvaluation(`{"progress_pct":1,"verdict":"continue","progress_pct":3}`)
	if e == nil || e.ProgressPct != 3 {
		t.Fatal(e)
	}
	if ParseEvaluation(`{"progress_pct":1.0,"verdict":"continue"}`) != nil || ParseExecutorResult(`{"note":1}`) != nil || ParseDefinition(`{"title":"missing criteria"}`) != nil {
		t.Fatal("typed shape accepted")
	}
	d := ParseDefinition(`{"title":"Goal","acceptance_criteria":[]}`)
	if d == nil || d.Title != "Goal" {
		t.Fatal(d)
	}
}
