package mcpstdio

import (
	"strings"
	"testing"

	"otto/internal/orderedjson"
)

func TestToolsValuesRecursiveCapThenOrderedRedaction(t *testing.T) {
	input := orderedjson.New()
	items := make([]any, 501)
	for i := range items {
		items[i] = orderedjson.New()
	}
	sensitive := serverObject(orderedjson.Entry{Key: "z_first", Value: "visible"}, orderedjson.Entry{Key: "password", Value: "synthetic password"}, orderedjson.Entry{Key: "nested", Value: []any{"safe"}})
	items[0] = sensitive
	items[500] = make([]any, 900)
	input.Set("z_first", items)
	input.Set("a_second", []any{1, 2})
	value, rows := toolsFinalize(input)
	if rows == nil || *rows != 501 {
		t.Fatalf("rows=%v; omitted arrays beyond cap must not be traversed", rows)
	}
	object := value.(*orderedjson.Object)
	array := serverValue(object, "z_first").([]any)
	if len(array) != 501 || array[500] != "[otto: truncated — 501 items, showing first 500]" {
		t.Fatal("source marker/count")
	}
	raw, err := orderedjson.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "synthetic password") || !strings.HasPrefix(string(raw), `{"z_first":[{"z_first":"visible","password":`) {
		t.Fatal("redaction or insertion order changed")
	}
	if sensitiveValue, _ := sensitive.Get("password"); sensitiveValue != "synthetic password" {
		t.Fatal("finalize mutated borrowed arguments")
	}
	_, scalarRows := toolsFinalize("safe")
	if scalarRows == nil || *scalarRows != 0 {
		t.Fatal("source always Some(0) for scalar finalized value")
	}
}
func TestToolsValuesSourceArgTypesAliasesAndOptionalQuery(t *testing.T) {
	parse := func(raw string) any {
		v, err := orderedjson.Decode([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, tc := range []struct{ raw, key, want string }{
		{`{}`, "x", "missing required string argument `x`"}, {`{"x":1}`, "x", "missing required string argument `x`"}, {`{"x":""}`, "x", "missing required string argument `x`"},
	} {
		if _, err := toolsArgString(parse(tc.raw), tc.key); err == nil || err.Error() != tc.want {
			t.Fatalf("arg string %v", err)
		}
	}
	if got, err := toolsArgString(parse(`{"x":" "}`), "x"); err != nil || got != " " {
		t.Fatal("native strings must not invent trim")
	}
	for _, tc := range []struct {
		raw, want string
		valid     bool
	}{
		{`{"number":52}`, "52", true}, {`{"pr_number":" +52 "}`, "52", true},
		{`{"number":null,"pr_number":52}`, "argument `number` must be a number", false},
		{`{"number":-1}`, "argument `number` must be a non-negative integer", false},
		{`{"number":1.0}`, "argument `number` must be a non-negative integer", false},
		{`{}`, "missing required integer argument `number` (or `pr_number`)", false},
	} {
		got, err := toolsArgPRNumber(parse(tc.raw))
		if tc.valid {
			if err != nil || got != 52 {
				t.Fatalf("PR got%d err%v", got, err)
			}
		} else {
			if err == nil || err.Error() != tc.want {
				t.Fatalf("PR error=%v", err)
			}
		}
	}
	args := parse(`{"ws":" a/b ","number":1.0,"bool":false,"obj":{"z":1,"a":2},"empty":"","array":[1],"null":null}`)
	got := toolsOptQuery(args, [][2]string{{"workspace_id", "ws"}, {"n", "number"}, {"b", "bool"}, {"filter", "obj"}, {"e", "empty"}, {"a", "array"}, {"v", "null"}})
	want := "&workspace_id=%20a%2Fb%20&n=1.0&b=false&filter=%7B%22z%22%3A1%2C%22a%22%3A2%7D"
	if got != want {
		t.Fatalf("optional synthetic query got%s want%s", got, want)
	}
}
