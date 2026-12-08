package skillstatic

import (
	"encoding/json"
	"testing"
)

func TestReportJSONPreservesSourceFloatAndEmptyVectors(t *testing.T) {
	raw, err := json.Marshal(SkillStaticReport{Verdict: "Ready", AverageScore: 5})
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"verdict":"Ready","average_score":5.0,"scorecard":[],"findings":[]}`
	if string(raw) != want {
		t.Fatalf("report JSON = %s, want %s", raw, want)
	}
}
