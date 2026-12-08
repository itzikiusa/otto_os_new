package serdejson

import (
	"encoding/json"
	"os"
	"testing"
)

func TestVariantIdentifierFrozenActionOracle(t *testing.T) {
	raw, err := os.ReadFile("testdata/variant-identifier-oracle.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		ID     string
		Raw    []byte
		Result struct {
			Category, Error, Path string
			Line, Column          int
		}
	}
	if err = json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) != 25 {
		t.Fatal(len(cases))
	}
	for _, c := range cases {
		t.Run(c.ID, func(t *testing.T) {
			_, e := Parse(c.Raw, Schema{Name: "Action", Fields: []Field{{Name: "action", Kind: VariantIdentifier, Required: true}}})
			if e == nil || e.Error() != c.Result.Error || e.Path != c.Result.Path || e.Line != c.Result.Line || e.Column != c.Result.Column || e.Category != Data {
				t.Fatalf("got %#v (%v), want %+v", e, e, c.Result)
			}
		})
	}
	for _, raw := range []string{`"broadcast"`, `"unknown"`} {
		p := parser{b: []byte(raw)}
		if e := p.typed(Field{Kind: VariantIdentifier}, ""); e != nil {
			t.Fatal(e)
		}
	}
}

func TestVariantIdentifierAllowedNamesUsesSharedEnumDiagnostic(t *testing.T) {
	p := parser{b: []byte(`"bogus"`)}
	e := p.typed(Field{Kind: VariantIdentifier, Variants: []string{"broadcast", "run_command"}}, "action")
	if e == nil || e.Error() != "action: unknown variant `bogus`, expected one of `broadcast`, `run_command` at line 1 column 7" {
		t.Fatal(e)
	}
}
