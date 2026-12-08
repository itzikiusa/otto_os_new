package skillmodel

import (
	"encoding/json"
	"math"
	"otto/internal/orderedjson"
	"testing"
)

func TestSourceFromValueDoesNotParseSelectedFloatBitsAgain(t *testing.T) {
	// serde_json::from_value visits the already selected F64; direct JSON parse
	// would run its decimal arithmetic a second time.
	chosen := math.Float64frombits(0x1c43c9463e02b092)
	weights := orderedjson.New()
	weights.Set("tests", chosen)
	weights.Set("lint", float64(1))
	weights.Set("diff", float64(1))
	weights.Set("review", float64(1))
	weights.Set("human", float64(1))
	v, e := FromValue[ScoreWeights](weights)
	if e != nil || math.Float64bits(v.Tests) != math.Float64bits(chosen) {
		t.Fatalf("%x %v", math.Float64bits(v.Tests), e)
	}
	raw := orderedjson.New()
	raw.Set("verdict", "ready")
	raw.Set("average_score", json.Number("18014399583223809"))
	raw.Set("scorecard", []any{})
	raw.Set("findings", []any{})
	r, e := FromValue[SkillStaticReport](raw)
	if e != nil || math.Float32bits(r.AverageScore) != 0x5a800001 {
		t.Fatalf("%x %v", math.Float32bits(r.AverageScore), e)
	}
	if _, e = FromValue[ScoreWeights](nil); e == nil {
		t.Fatal("null accepted as source struct")
	}
}
