package serdejson

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestContentValuePreservesSourceNumericKindsAndWideIntegers(t *testing.T) {
	s := Schema{Name: "ValueReq", Fields: []Field{{Name: "n", Kind: Uint32, Required: true}}}
	_, e := ParseContentValue(map[string]any{"n": float64(1)}, s)
	if e == nil || e.Message != "invalid type: floating point `1.0`, expected u32" || e.Line != 0 {
		t.Fatal(e)
	}
	s.Fields[0].Kind = Uint64
	fields, e := ParseContentValue(map[string]any{"n": uint64(^uint64(0))}, s)
	if e != nil || string(fields["n"]) != "18446744073709551615" {
		t.Fatal(fields, e)
	}
	fields, e = ParseContentValue(map[string]any{"n": json.Number("18446744073709551615")}, s)
	if e != nil || string(fields["n"]) != "18446744073709551615" {
		t.Fatal(fields, e)
	}
}

func TestContentValueDoesNotReapplyJSONCaptureDepthOrDuplicates(t *testing.T) {
	var deep any = "leaf"
	for i := 0; i < 200; i++ {
		deep = []any{deep}
	}
	s := Schema{Name: "Cached", Fields: []Field{{Name: "name", Kind: String, Required: true}}}
	value := map[string]any{"name": "first", "unknown": deep}
	value["name"] = "last" // Value already collapsed duplicate members.
	fields, e := ParseContentValue(value, s)
	if e != nil || string(fields["name"]) != `"last"` {
		t.Fatal(fields, e)
	}
	value["name"] = deep
	_, e = ParseContentValue(value, s)
	if e == nil || !strings.Contains(e.Message, "sequence, expected a string") || e.Line != 0 {
		t.Fatal(e)
	}
}
