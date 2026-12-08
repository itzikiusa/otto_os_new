package textutil

import (
	"otto/internal/orderedjson"
	"reflect"
	"testing"
)

func TestRawJSONPredicatePreservesCandidateBytesAndContinuesAfterDecoys(t *testing.T) {
	want := `{"z":1.00, "a":18446744073709551615,"z":-0}`
	seen := []string{}
	got, ok := ExtractJSONRawWhere(`decoy {} overflow {"x":1e999} surrogate {"x":"\ud800"} `+want, func(raw string) bool {
		seen = append(seen, raw)
		v, err := orderedjson.Decode([]byte(raw))
		if err != nil {
			return false
		}
		o, ok := v.(*orderedjson.Object)
		if !ok {
			return false
		}
		_, found := o.Get("z")
		return found
	})
	if !ok || got != want || len(seen) != 4 {
		t.Fatal(got, seen, ok)
	}
}
func TestRawJSONFencePrecedenceAndRejectedFenceRevisited(t *testing.T) {
	text := "early {\"accept\":true} then ```json\n {\"z\":-0.0, \"a\":1e0} \n```"
	var seen []string
	got, ok := ExtractJSONRawWhere(text, func(raw string) bool { seen = append(seen, raw); return len(seen) == 3 })
	want := `{"z":-0.0, "a":1e0}`
	if !ok || got != want || !reflect.DeepEqual(seen, []string{want, `{"accept":true}`, want}) {
		t.Fatal(got, ok, seen)
	}
	got, ok = ExtractJSONRawWhere("```json\n [1.00, -0] \n```", func(string) bool { return true })
	if !ok || got != `[1.00, -0]` {
		t.Fatal(got, ok)
	}
}
func TestRawJSONVisitorDoesNotClaimToValidateCandidate(t *testing.T) {
	// Structural spans are delegated to the strict caller, avoiding a second
	// source-JSON parser/materializer in this raw scanner.
	got, ok := ExtractJSONRawWhere("{not JSON}", func(string) bool { return true })
	if !ok || got != "{not JSON}" {
		t.Fatal(got, ok)
	}
}
