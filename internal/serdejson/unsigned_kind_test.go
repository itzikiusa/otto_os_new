package serdejson

import (
	"encoding/json"
	"os"
	"testing"
)

func TestUnsignedKindsFrozenRustOracleCoordinates(t *testing.T) {
	raw, e := os.ReadFile("testdata/unsigned-oracle.json")
	if e != nil {
		t.Fatal(e)
	}
	var cases []struct {
		ID, Schema string
		Raw        []byte
		Result     struct {
			Category, Error, Path string
			Line, Column          int
		}
	}
	if e = json.Unmarshal(raw, &cases); e != nil {
		t.Fatal(e)
	}
	if len(cases) != 92 {
		t.Fatal("incomplete source corpus", len(cases))
	}
	kinds := map[string]Kind{"u8": Uint8, "u32": Uint32, "u64": Uint64, "usize": Usize}
	for _, c := range cases {
		t.Run(c.ID, func(t *testing.T) {
			p := parser{b: c.Raw}
			err := p.typed(Field{Kind: kinds[c.Schema]}, "")
			if err == nil && (p.peek() != 0 || p.i != len(p.b)) {
				err = p.err(400, "", "trailing characters", p.i+1)
			}
			if c.Result.Category == "ok" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || err.Error() != c.Result.Error || err.Path != c.Result.Path || err.Line != c.Result.Line || err.Column != c.Result.Column {
				t.Fatalf("got %#v want %#v", err, c.Result)
			}
			if (err.Category == Data) != (c.Result.Category == "data") {
				t.Fatal("category", err)
			}
		})
	}
}
func TestUnsignedKindsRejectContainersBeforeConsumption(t *testing.T) {
	schema := Schema{Name: "Comment", Fields: []Field{{Name: "line", Kind: Uint32, Nullable: true}}}
	for _, c := range []struct {
		raw, message string
		column       int
	}{
		{`{"line":[]}`, "invalid type: sequence, expected u32", 8},
		{`{"line":{}}`, "invalid type: map, expected u32", 8},
		{`{"line":[`, "invalid type: sequence, expected u32", 8},
		{`{"line":{"broken":`, "invalid type: map, expected u32", 8},
		{`[[]]`, "invalid type: sequence, expected u32", 1},
		{`{"line":1.0}`, "invalid type: floating point `1.0`, expected u32", 11},
		{`{"line":-1}`, "invalid value: integer `-1`, expected u32", 10},
	} {
		_, e := Parse([]byte(c.raw), schema)
		if e == nil || e.Message != c.message || e.Path != map[bool]string{true: "[0]", false: "line"}[c.raw == `[[]]`] || e.Line != 1 || e.Column != c.column {
			t.Fatalf("%s got %#v", c.raw, e)
		}
	}
	for _, raw := range []string{`{}`, `{"line":null}`, `{"line":4294967295}`, `[null]`} {
		if _, e := Parse([]byte(raw), schema); e != nil {
			t.Fatal(raw, e)
		}
	}
}
