package redact

import (
	"otto/internal/orderedjson"
	"reflect"
	"testing"
)

func TestOrderedJSONRecursesWithoutLeakingOrReordering(t *testing.T) {
	input, err := orderedjson.Decode([]byte(`{"z_nested":[{"z_password":{"email":"synthetic@example.com"},"a_value":"other@example.com"}],"a_secret_token":"synthetic","last":18446744073709551615}`))
	if err != nil {
		t.Fatal(err)
	}
	got := RedactJSON(input)
	raw, err := orderedjson.Marshal(got.Value)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"z_nested":[{"z_password":"[redacted]","a_value":"[redacted]"}],"a_secret_token":"[redacted]","last":18446744073709551615}`
	if string(raw) != want {
		t.Fatal("ordered nested redaction/order mismatch")
	}
	if !reflect.DeepEqual(got.Hits, []RedactionHit{{"email", 1}, {"password", 1}, {"secret", 1}}) {
		t.Fatalf("key-priority/tallies=%v", got.Hits)
	}
	original, _ := orderedjson.Marshal(input)
	if string(original) == want {
		t.Fatal("redaction mutated input")
	}
}
