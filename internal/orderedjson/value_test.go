package orderedjson

import (
	"math"
	"strings"
	"testing"
)

func TestDecodeKeepsInsertionAndDuplicatePosition(t *testing.T) {
	value, err := Decode([]byte(`{"z":1,"a":{"y":2,"b":3},"z":4}`))
	if err != nil {
		t.Fatal(err)
	}
	object, ok := value.(*Object)
	if !ok {
		t.Fatalf("root %T", value)
	}
	if object.Len() != 2 {
		t.Fatal("duplicate key retained twice")
	}
	raw, err := Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"z":4,"a":{"y":2,"b":3}}` {
		t.Fatalf("ordered duplicate replacement=%s", raw)
	}
	object.Set("last", true)
	object.Set("z", int64(5))
	if got, _ := Marshal(object); string(got) != `{"z":5,"a":{"y":2,"b":3},"last":true}` {
		t.Fatalf("Set order=%s", got)
	}
}
func TestSourceScalarKindsUnicodeAndValidation(t *testing.T) {
	raw := []byte(`{"z":-0.0,"f":1.0,"u":18446744073709551615,"text":"<>& "}`)
	value, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Marshal(value)
	if err != nil || string(got) != string(raw) {
		t.Fatalf("scalar roundtrip=%s %v", got, err)
	}
	for _, bad := range []string{`{"x":"\ud800"}`, `[1,]`, `true false`, strings.Repeat("[", 129) + strings.Repeat("]", 129)} {
		if _, err := Decode([]byte(bad)); err == nil {
			t.Fatal("source invalid value accepted")
		}
	}
}
func TestCloneOwnsNestedOrder(t *testing.T) {
	value, err := Decode([]byte(`{"z":{"last":[]},"a":1}`))
	if err != nil {
		t.Fatal(err)
	}
	copied := Clone(value).(*Object)
	nested, _ := copied.Get("z")
	nested.(*Object).Set("added", false)
	raw, _ := Marshal(value)
	if string(raw) != `{"z":{"last":[]},"a":1}` {
		t.Fatalf("clone aliased %s", raw)
	}
}

func TestSourceFloatSerializationDoesNotReparse(t *testing.T) {
	for _, tt := range []struct {
		value float64
		want  string
	}{{6.62607015e-34, "6.62607015e-34"}, {math.NaN(), "null"}, {math.Inf(1), "null"}, {math.Copysign(0, -1), "-0.0"}} {
		raw, err := Marshal(tt.value)
		if err != nil || string(raw) != tt.want {
			t.Fatalf("source f64=%s %v want%s", raw, err, tt.want)
		}
	}
}

// serde_json Map::remove with preserve_order delegates to swap_remove.
func TestSourceRemoveSwapsLastEntry(t *testing.T) {
	value, err := Decode([]byte(`{"first":1,"middle":2,"last":3}`))
	if err != nil {
		t.Fatal(err)
	}
	object := value.(*Object)
	object.Remove("first")
	raw, _ := Marshal(object)
	if string(raw) != `{"last":3,"middle":2}` {
		t.Fatalf("source swap removal=%s", raw)
	}
}
