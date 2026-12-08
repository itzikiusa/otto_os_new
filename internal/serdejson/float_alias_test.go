package serdejson

import (
	"encoding/json"
	"math"
	"os"
	"strings"
	"testing"
)

func TestFloatAndAliasesFrozenRustOracle(t *testing.T) {
	raw, err := os.ReadFile("testdata/f64-alias-oracle.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		ID, Schema string
		Raw        []byte
		Result     struct {
			Category, Error, Path string
			Line, Column          int
			Value                 json.RawMessage
		}
	}
	if err = json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) != 130 {
		t.Fatal(len(cases))
	}
	for _, c := range cases {
		t.Run(c.ID, func(t *testing.T) {
			p := parser{b: c.Raw}
			var e *Error
			value := json.RawMessage(c.Raw)
			if c.Schema == "f64" {
				e = p.typed(Field{Kind: Float64}, "")
			} else {
				var fields map[string]json.RawMessage
				fields, e = p.structure(Schema{Name: "CostAlias", Fields: []Field{{Name: "cost_usd", Aliases: []string{"cost"}, Kind: Float64, Required: true}}}, "")
				value = fields["cost_usd"]
			}
			if e == nil && (p.peek() != 0 || p.i != len(p.b)) {
				e = p.err(400, "", "trailing characters", p.i+1)
			}
			if c.Result.Category == "ok" {
				if e != nil {
					t.Fatal(e)
				}
				n, err := parseNumber(string(value))
				if err != nil {
					t.Fatal(err)
				}
				got := n.floating
				if n.kind == unsignedNumber {
					got = float64(n.unsigned)
				} else if n.kind == signedNumber {
					got = float64(n.signed)
				}
				wantRaw := c.Result.Value
				if c.Schema != "f64" {
					var m map[string]json.RawMessage
					if err := json.Unmarshal(wantRaw, &m); err != nil {
						t.Fatal(err)
					}
					wantRaw = m["cost_usd"]
				}
				var want float64
				if err := json.Unmarshal(wantRaw, &want); err != nil {
					t.Fatal(err)
				}
				if math.Float64bits(got) != math.Float64bits(want) {
					t.Fatalf("got %.18g want %.18g", got, want)
				}
				return
			}
			if e == nil {
				t.Fatal("source failure accepted", c.Result.Error)
			}
			actual := *e
			if strings.HasSuffix(c.Schema, "Plain") {
				actual.Path = ""
				actual.pathPresent = false
			}
			path := c.Result.Path
			if path == "." {
				path = ""
			}
			if actual.Error() != c.Result.Error || actual.Path != path || actual.Line != c.Result.Line || actual.Column != c.Result.Column {
				t.Fatalf("got %#v (%v), want %+v", actual, &actual, c.Result)
			}
			if (actual.Category == Data) != (c.Result.Category == "data") {
				t.Fatal("category", actual)
			}
		})
	}
}
