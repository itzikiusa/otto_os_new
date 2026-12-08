package serdejson

import (
	"encoding/json"
	"strings"
	"testing"
)

func fixedArraySchema(n int) Schema {
	return Schema{Name: "Vector", Fields: []Field{{Name: "v", Kind: Array, FixedLength: &n, Element: &Field{Kind: Float64}, Required: true}}}
}

// serde_core1.0.228 de/impls.rs ArrayVisitor, serde_json1.0.151
// value/de.rs visit_array and de.rs end_seq are the pinned source oracle.
func TestFixedArrayValueVisitorExactLengthAndTypeOrder(t *testing.T) {
	for _, c := range []struct {
		raw  string
		n    int
		want string
	}{{`{"v":false}`, 3, "invalid type: boolean `false`, expected an array of length 3"}, {`{"v":[]}`, 3, "invalid length 0, expected an array of length 3"}, {`{"v":[1,2]}`, 3, "invalid length 2, expected an array of length 3"}, {`{"v":[1,2,3,false]}`, 3, "invalid length 4, expected fewer elements in array"}, {`{"v":[1,false,3,4]}`, 3, "invalid type: boolean `false`, expected f64"}, {`{"v":false}`, 0, "invalid type: boolean `false`, expected an empty array"}, {`{"v":[false]}`, 0, "invalid length 1, expected fewer elements in array"}} {
		var v any
		d := json.NewDecoder(strings.NewReader(c.raw))
		d.UseNumber()
		if e := d.Decode(&v); e != nil {
			t.Fatal(e)
		}
		_, e := ParseContentValue(v, fixedArraySchema(c.n))
		if e == nil || e.Error() != c.want || e.Line != 0 || e.Path != "" {
			t.Errorf("%s n%d: %v want %s", c.raw, c.n, e, c.want)
		}
	}
	for _, c := range []struct {
		raw string
		n   int
	}{{`{"v":[1,2,3]}`, 3}, {`{"v":[]}`, 0}} {
		var v any
		_ = json.Unmarshal([]byte(c.raw), &v)
		if _, e := ParseContentValue(v, fixedArraySchema(c.n)); e != nil {
			t.Error(e)
		}
	}
}
func TestFixedArrayRawTupleLeavesExtraValueUnvisited(t *testing.T) {
	for _, c := range []struct {
		raw  string
		n    int
		want string
	}{{`{"v":[1,2,3,false]}`, 3, "trailing characters"}, {`{"v":[1,2,3,]}`, 3, "trailing comma"}, {`{"v":[false]}`, 0, "trailing characters"}, {`{"v":[1,2]}`, 3, "invalid length 2, expected an array of length 3"}} {
		_, e := Parse([]byte(c.raw), fixedArraySchema(c.n))
		if e == nil || !strings.Contains(e.Message, c.want) {
			t.Error(c, e)
		}
	}
	if _, e := Parse([]byte(`{"v":[]}`), fixedArraySchema(0)); e != nil {
		t.Fatal(e)
	}
	if _, e := Parse([]byte(`{"v":[1,2,3]}`), fixedArraySchema(3)); e != nil {
		t.Fatal(e)
	}
}
func TestFixedArrayOptInLeavesVariableArraysUnchanged(t *testing.T) {
	for _, raw := range []string{`{"v":[]}`, `{"v":[1]}`, `{"v":[1,2,3,4]}`} {
		s := fixedArraySchema(0)
		s.Fields[0].FixedLength = nil
		if _, e := Parse([]byte(raw), s); e != nil {
			t.Error(raw, e)
		}
	}
}
