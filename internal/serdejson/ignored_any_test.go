package serdejson

import "testing"

func TestIgnoredAnyTypedFieldKeepsSourceIgnoredValueSemantics(t *testing.T) {
	for _, raw := range []string{`"\ud800"`, `1e999`, `["\ud800",1e999]`, `{"nested":"\ud800"}`} {
		if _, n, e := DecodeFieldPrefix([]byte(raw), Field{Kind: IgnoredAny}); e != nil || n != len(raw) {
			t.Fatalf("%s n=%d %v", raw, n, e)
		}
		if _, _, e := DecodeFieldPrefix([]byte(raw), Field{Kind: Value}); e == nil {
			t.Fatalf("strict Value accepted %s", raw)
		}
	}
	for _, raw := range []string{`[`, `{"x":}`} {
		if _, _, e := DecodeFieldPrefix([]byte(raw), Field{Kind: IgnoredAny}); e == nil {
			t.Fatalf("accepted malformed value or key %s", raw)
		}
	}
	if _, e := VisitMapPrefix([]byte(`{"\ud800":0}`), func(string) (Field, *Error) { return Field{Kind: IgnoredAny}, nil }); e == nil {
		t.Fatal("outer visited map key must remain strict")
	}
}
