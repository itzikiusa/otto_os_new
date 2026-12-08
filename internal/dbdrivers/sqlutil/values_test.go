package sqlutil

import (
	"math"
	"testing"
)

func TestFloatToJSONNullsAbsentAndNonfinite(t *testing.T) {
	if FloatToJSON(nil) != nil {
		t.Fatal("nil")
	}
	for _, v := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if FloatToJSON(&v) != nil {
			t.Fatal(v)
		}
	}
	v := 1.5
	if FloatToJSON(&v) != 1.5 {
		t.Fatal(v)
	}
}
