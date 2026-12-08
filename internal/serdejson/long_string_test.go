package serdejson

import (
	"encoding/json"
	"strings"
	"testing"
)

// The scan crosses multiple cooperative boundaries while preserving the same
// strict UTF-8/escape precedence and exact byte columns as the small oracle.
func TestLongStringPreservesUTF8EscapeOrderAndColumns(t *testing.T) {
	schema := Schema{Name: "Long", Fields: []Field{{Name: "value", Kind: String, Required: true}}}
	pad := strings.Repeat("x", 192*1024)
	for _, tail := range []string{`é😀\n\uD83D\uDE00`, `bad\q`, string([]byte{0xff}) + `\q`, string([]byte{0xff}), `\uD800`, `\uDC00`, "control\x01"} {
		short := []byte(`{"value":"` + tail + `"}`)
		long := []byte(`{"value":"` + pad + tail + `"}`)
		baseline, smallErr := Parse(short, schema)
		value, e := Parse(long, schema)
		if smallErr != nil {
			if e == nil || e.Category != smallErr.Category || e.Message != smallErr.Message || e.Path != smallErr.Path || e.Line != smallErr.Line || e.Column != smallErr.Column+len(pad) {
				t.Fatalf("tail%q: short%v long%v", tail, smallErr, e)
			}
			continue
		}
		if e != nil {
			t.Fatal(e)
		}
		var a, b string
		if json.Unmarshal(baseline["value"], &a) != nil || json.Unmarshal(value["value"], &b) != nil || b != pad+a {
			t.Fatalf("long decoded value drift for%q", tail)
		}
	}
	unknown := []byte(`{"unknown":"` + pad + `\uDC00","value":"ok"}`)
	if _, e := Parse(unknown, schema); e != nil {
		t.Fatal("IgnoredAny must retain source surrogate tolerance", e)
	}
}
