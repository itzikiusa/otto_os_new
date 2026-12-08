package productrepo

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func TestAnnotationWireRetainsSourceF64KindsAndNullNonfinite(t *testing.T) {
	b, e := json.Marshal(MockupAnnotation{ID: "pin", XPct: 1, YPct: math.Copysign(0, -1)})
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(string(b), `"x_pct":1.0,"y_pct":-0.0`) {
		t.Fatal("source f64 kind/order lost", string(b))
	}
	b, e = json.Marshal(MockupAnnotation{XPct: math.NaN(), YPct: math.Inf(1)})
	if e != nil || !strings.Contains(string(b), `"x_pct":null,"y_pct":null`) {
		t.Fatal(string(b), e)
	}
}
