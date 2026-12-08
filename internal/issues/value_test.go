package issues

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestIssueValueCompactSourceRepresentation(t *testing.T) {
	v := map[string]any{"markup": "<>&\u2028", "literal": `\u2028`, "number": float64(1), "wide": json.Number("9007199254740993")}
	want := "{\"literal\":\"\\\\u2028\",\"markup\":\"<>&\u2028\",\"number\":1.0,\"wide\":9007199254740993}"
	if got := issueCompactValue(v); got != want {
		t.Fatalf("got%q want%q", got, want)
	}
	if got := issueValueString(v); got != want {
		t.Fatalf("source readback Value display got%q want%q", got, want)
	}
	if got := StringifyValue(json.Number("9007199254740993")); got != "9007199254740993" {
		t.Fatal(got)
	}
}
func TestIssueTypedValueDoesNotReparseAt128(t *testing.T) {
	var v any = "leaf"
	for i := 0; i < 300; i++ {
		v = []any{v}
	}
	got := issueCompactValue(v)
	if !strings.Contains(got, `"leaf"`) || len(got) != 606 {
		t.Fatal(len(got))
	}
}
func TestIssueTypedIntegerWidthsMatchSourceValue(t *testing.T) {
	for _, v := range []any{uint(1), uint8(1), uint16(1), uint32(1), uint64(1), int8(1), int16(1), int32(1), int64(1)} {
		if n, ok := issueInt64(v); !ok || n != 1 {
			t.Fatalf("%T got %d,%v", v, n, ok)
		}
	}
	before := map[string]any{"x": json.Number("9007199254740993")}
	issueCompactValue(before)
	if !reflect.DeepEqual(before, map[string]any{"x": json.Number("9007199254740993")}) {
		t.Fatal("mutated caller")
	}
}
