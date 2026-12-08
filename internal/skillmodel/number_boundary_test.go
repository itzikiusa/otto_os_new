package skillmodel

import (
	"encoding/json"
	"math"
	"testing"
)

func TestSourceOptionalFloat64UsesSourceNumberMaterialization(t *testing.T) {
	var v SkillEval
	e := json.Unmarshal([]byte(`{"id":"e","workspace_id":"w","source_skill":"s","task":"t","impl_cli":"c","target_iterations":1,"status":"done","best_score":1000000000000000.1,"created_at":"2020-01-01T00:00:00Z"}`), &v)
	if e != nil {
		t.Fatal(e)
	}
	if v.BestScore == nil || math.Float64bits(*v.BestScore) != 0x430c6bf526340000 {
		t.Fatalf("got %v; source serde_json151 selects1000000000000000.0", v.BestScore)
	}
}
func TestSourceFloat32IntegerVisitorDoesNotDoubleRoundViaF64(t *testing.T) {
	var v SkillReviewSummary
	e := json.Unmarshal([]byte(`{"verdict":"Ready","average_score":18014399583223809,"scorecard":[],"findings":[]}`), &v)
	if e != nil {
		t.Fatal(e)
	}
	if bits := math.Float32bits(v.AverageScore); bits != 0x5a800001 {
		t.Fatalf("bits=%08x sourceu64 asf32 directroundsnext", bits)
	}
}
