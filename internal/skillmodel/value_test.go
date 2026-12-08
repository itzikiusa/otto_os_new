package skillmodel

import (
	"math"
	"otto/internal/orderedjson"
	"testing"
)

func TestSourceToValueRetainsF64BitsAndWidensF32InsteadOfTextReparse(t *testing.T) {
	f := float64(1000000000000000.1)
	v, e := ToValue(ScoreWeights{Tests: f})
	if e != nil {
		t.Fatal(e)
	}
	o := v.(*orderedjson.Object)
	x, _ := o.Get("tests")
	if got, ok := x.(float64); !ok || math.Float64bits(got) != math.Float64bits(f) {
		t.Fatal(x)
	}
	v, e = ToValue(SkillStaticReport{AverageScore: .1})
	if e != nil {
		t.Fatal(e)
	}
	o = v.(*orderedjson.Object)
	x, _ = o.Get("average_score")
	if got, ok := x.(float64); !ok || math.Float64bits(got) != math.Float64bits(float64(float32(.1))) {
		t.Fatal(x)
	}
	raw, e := orderedjson.Marshal(v)
	if e != nil || string(raw) != `{"verdict":"","average_score":0.10000000149011612,"scorecard":[],"findings":[]}` {
		t.Fatal(string(raw), e)
	}
}
func TestSourceToValueOwnsArbitraryConfigWithoutChangingMaterializedKinds(t *testing.T) {
	cfg := orderedjson.New()
	cfg.Set("n", float64(math.Copysign(0, -1)))
	v, e := ToValue(SkillEval{Config: cfg})
	if e != nil {
		t.Fatal(e)
	}
	cfg.Set("n", 1)
	o := v.(*orderedjson.Object)
	x, _ := o.Get("config")
	n, _ := x.(*orderedjson.Object).Get("n")
	if f, ok := n.(float64); !ok || !math.Signbit(f) || f != 0 {
		t.Fatal(n)
	}
}
