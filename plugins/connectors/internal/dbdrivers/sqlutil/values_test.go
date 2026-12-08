package sqlutil

import (
	"math"
	"testing"
)

func TestFloatToJSONPreservesNonfiniteAsText(t *testing.T) {
	if value := FloatToJSON(nil); value != nil {
		t.Fatalf("SQL null got %#v", value)
	}
	for _, tc := range []struct {
		value float64
		want  any
	}{{math.NaN(), "NaN"}, {math.Inf(1), "Infinity"}, {math.Inf(-1), "-Infinity"}, {1.5, 1.5}} {
		if got := FloatToJSON(&tc.value); got != tc.want {
			t.Fatalf("%v got %#v want %#v", tc.value, got, tc.want)
		}
	}
}
