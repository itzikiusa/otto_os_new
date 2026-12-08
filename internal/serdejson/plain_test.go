package serdejson

import (
	"encoding/json"
	"os"
	"testing"
)

func TestPlainUsesSameSourceFormatterWithoutMutatingPathMetadata(t *testing.T) {
	raw, e := os.ReadFile("testdata/f64-alias-oracle.json")
	if e != nil {
		t.Fatal(e)
	}
	var cases []struct {
		ID, Schema string
		Raw        []byte
		Result     struct{ Category, Error string }
	}
	if e = json.Unmarshal(raw, &cases); e != nil {
		t.Fatal(e)
	}
	for _, c := range cases {
		if c.Schema != "CostAliasPlain" || c.Result.Category == "ok" {
			continue
		}
		t.Run(c.ID, func(t *testing.T) {
			_, e := Parse(c.Raw, Schema{Name: "CostAlias", Fields: []Field{{Name: "cost_usd", Aliases: []string{"cost"}, Kind: Float64, Required: true}}})
			if e == nil {
				t.Fatal("expected error")
			}
			before := *e
			if got := e.Plain(); got != c.Result.Error {
				t.Fatal(got, c.Result.Error)
			}
			if *e != before {
				t.Fatal("error mutated")
			}
		})
	}
	for _, e := range []*Error{{Category: Data, Message: "payload", Path: "", pathPresent: true}, {Category: Syntax, Message: "key", Path: "?", suppressPath: true, Line: 1, Column: 2}} {
		before := *e
		want := *e
		want.Path = ""
		want.pathPresent = false
		want.suppressPath = false
		if e.Plain() != want.Error() || *e != before {
			t.Fatal(e)
		}
	}
}
