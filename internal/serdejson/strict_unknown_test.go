package serdejson

import "testing"

func TestStrictUnknownPreservesEncounterOrderWithoutOrdinaryDrift(t *testing.T) {
	schema := Schema{Name: "Action", StrictUnknown: true, Fields: []Field{{Name: "action", Kind: VariantIdentifier}}}
	_, e := Parse([]byte(`{"future":"\ud800","action":false}`), schema)
	if e == nil || e.Category != Syntax || e.Path != "future" || e.Message != "unexpected end of hex escape" {
		t.Fatal(e)
	}
	_, e = Parse([]byte(`{"action":false,"future":"\ud800"}`), schema)
	if e == nil || e.Category != Data || e.Path != "action" || e.Message != "invalid type: boolean `false`, expected variant identifier" {
		t.Fatal(e)
	}
	if _, e = Parse([]byte(`{"future":1,"future":2,"action":"broadcast"}`), schema); e != nil {
		t.Fatal(e)
	}
	schema.StrictUnknown = false
	if _, e = Parse([]byte(`{"future":"\ud800","action":"broadcast"}`), schema); e != nil {
		t.Fatal("ordinary IgnoredAny changed", e)
	}
}
