package product

import (
	"encoding/json"
	"testing"
)

func TestSourceExtractJSONBlockFindsJSONInFence(t *testing.T) {
	v, ok := ExtractJSONBlock("Here is the result:\n```json\n{\"a\":1}\n```\n")
	if !ok || v.(map[string]any)["a"] != json.Number("1") {
		t.Fatal("fenced field")
	}
}
func TestSourceExtractJSONBlockFindsBareObject(t *testing.T) {
	v, ok := ExtractJSONBlock(`Some prose. {"key": "value", "n": 42}`)
	if !ok {
		t.Fatal("no object")
	}
	if v.(map[string]any)["key"] != "value" {
		t.Fatal("key mismatch")
	}
	if v.(map[string]any)["n"] != json.Number("42") {
		t.Fatal("number mismatch")
	}
}
func TestSourceExtractJSONBlockReturnsNoneForProse(t *testing.T) {
	if _, ok := ExtractJSONBlock("This is just some text without any JSON at all."); ok {
		t.Fatal("prose parsed")
	}
}
func TestSourceExtractJSONBlockFenceWinsOverProseBrace(t *testing.T) {
	v, ok := ExtractJSONBlock("intro text { not json } then\n```json\n{\"a\":1}\n```")
	if !ok || v.(map[string]any)["a"] != json.Number("1") {
		t.Fatal("fence did not win")
	}
	if _, present := v.(map[string]any)["not"]; present {
		t.Fatal("prose used")
	}
}
func TestSourceExtractJSONAsSkipsDecoyShape(t *testing.T) {
	input := `Config is ` + "`" + `{"name":"svc"}` + "`" + `. {"plan_markdown":"# Plan"}`
	p, ok := extractPlanFindings(input)
	if !ok || p.PlanMarkdown != "# Plan" {
		t.Fatal("decoy shadowed plan")
	}
	v, _ := ExtractJSONBlock(input)
	if _, ok := decodePlanFindingsValue(v); ok {
		t.Fatal("decoy fit plan")
	}
}
func TestSourceExtractJSONBlockEmptyStringReturnsNone(t *testing.T) {
	if _, ok := ExtractJSONBlock(""); ok {
		t.Fatal("empty parsed")
	}
}
func TestSourceExtractJSONBlockNestedJSONBalanced(t *testing.T) {
	v, ok := ExtractJSONBlock(`{"outer":{"inner":"yes"},"list":[1,2,3]}`)
	if !ok || v.(map[string]any)["outer"].(map[string]any)["inner"] != "yes" {
		t.Fatal("nested mismatch")
	}
}
func TestSourceSummaryFindingsParsesSummarizerSchema(t *testing.T) {
	raw := "```json\n" + `{"summary":"consolidated","questions":[{"text":"q","rationale":"r","category":"scope"}],"related_repos":["a"],"functionalities":["f"],"integration_points":["i"],"risks":["x"],"suggested_learnings":[{"kind":"pattern","title":"t","body":"b"}],"conflict_notes":"resolved X"}` + "\n```"
	p, ok := parseSummaryFindings(raw)
	if !ok {
		t.Fatal("no summary")
	}
	if p.Summary != "consolidated" {
		t.Fatal("summary")
	}
	if len(p.Questions) != 1 {
		t.Fatal("questions count")
	}
	if p.Questions[0].Text != "q" {
		t.Fatal("question")
	}
	if len(p.SuggestedLearnings) != 1 {
		t.Fatal("learnings count")
	}
	if p.ConflictNotes != "resolved X" {
		t.Fatal("conflicts")
	}
}
func TestFindingsSerdeValueAndTypedBoundaries(t *testing.T) {
	for _, raw := range []string{`{"summary":null}`, `{"summary":7}`, `{"summary":"x","questions":[{}]}`, `{"summary":"x","questions":null}`, `{"summary":"x","extra":1e999}`, `{"summary":"x","extra":"\ud800"}`} {
		if _, ok := parseSummaryFindings(raw); ok {
			t.Fatalf("accepted %s", raw)
		}
	}
	p, ok := parseSummaryFindings(`{} {"summary":"first","summary":"last","questions":[["q"]]}`)
	if !ok || p.Summary != "last" || len(p.Questions) != 1 || p.Questions[0].Text != "q" || p.Questions[0].Rationale != "" {
		t.Fatalf("Value lastwins+positional/default %#+v %v", p, ok)
	}
	p, ok = parseSummaryFindings(`{"questions":[]}`)
	if !ok || p.Summary != "" || len(p.Risks) != 0 {
		t.Fatalf("defaults %#+v %v", p, ok)
	}
	if _, ok := parseSummaryFindings(`{"summary":null} {"summary":"later valid"}`); ok {
		t.Fatal("summary anchor source stops at first matching Value even if typed decode fails")
	}
	r, ok := extractRewriteFindings(`{"title":"t","body_markdown":"b","change_notes":"c"}`)
	if !ok || r.BodyMarkdown != "b" {
		t.Fatal("rewrite fields")
	}
	if _, ok := extractRewriteFindings(`{"title":"t","body_markdown":"b"}`); ok {
		t.Fatal("missing required rewrite field")
	}
	f, ok := extractFindings(`{"summary":"x","related_repos":[],"functionalities":[],"integration_points":[],"risks":[],"open_questions":[],"suggested_learnings":[]}`)
	if !ok || f.Summary != "x" {
		t.Fatal("analysis fields")
	}
	if _, ok := extractFindings(`{"summary":"x"}`); ok {
		t.Fatal("analysis fields defaulted despite required source schema")
	}
}
