package serdejson

import (
	"encoding/json"
	"strings"
	"testing"
)

func broadcastDecode(raw []byte) (int, *Error) {
	_, n, e := DecodePrefix(raw, Schema{Name: "Action", StrictUnknown: true, Fields: []Field{{Name: "action", Kind: VariantIdentifier, Variants: []string{"broadcast"}, Required: true}}})
	if e != nil {
		return n, e
	}
	_, e = ParseContent(raw[:n], Schema{Name: "variant Action::Broadcast", Fields: []Field{{Name: "text", Kind: String, Required: true}}})
	return n, e
}

func TestCustomFieldNestedSourcePositionAndStrictOrdering(t *testing.T) {
	action := Field{Decode: broadcastDecode}
	for _, c := range []struct {
		raw, path, message string
		column             int
	}{
		{`[{"action":"broadcast","text":null}]`, "[0]", "invalid type: null, expected a string", 36},
		{`[{"action":false,"future":"\ud800"}]`, "[0].action", "invalid type: boolean `false`, expected variant identifier", 16},
		{`[{"future":"\ud800","action":false}]`, "[0].future", "unexpected end of hex escape", 19},
	} {
		_, e := ParseField([]byte(c.raw), Field{Kind: Array, Element: &action})
		if e == nil || e.Path != c.path || e.Column != c.column || e.Line != 1 || e.Message != c.message {
			t.Fatalf("%s: %#v", c.raw, e)
		}
	}
	raw, e := ParseField([]byte(`[{"action":"broadcast","text":"yes"}]`), Field{Kind: Array, Element: &action})
	if e != nil || !json.Valid(raw) {
		t.Fatal(string(raw), e)
	}
	_, e = ParseField([]byte(`{"action":"broadcast","text":null}`), action)
	if e == nil || e.Line != 0 || e.Path != "" {
		t.Fatal(e)
	}
	_, e = ParseField([]byte(`[{"action":false,"future":[}]`), Field{Kind: Array, Element: &action})
	if e == nil || !strings.Contains(e.Message, "expected variant identifier") {
		t.Fatal("callback lost early type error", e)
	}
}

func TestCustomFieldInvalidDecoderBoundsAndProgress(t *testing.T) {
	for _, n := range []int{-1, 0, 5} {
		_, e := ParseField([]byte(`null`), Field{Decode: func([]byte) (int, *Error) { return n, nil }})
		if e == nil || !strings.Contains(e.Message, "decoder consumed invalid byte count") {
			t.Fatal(n, e)
		}
	}
}
