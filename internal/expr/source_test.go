package expr

import (
	"encoding/json"
	"strings"
	"testing"
)

// The direct otto-core/src/expr.rs source cases, grouped without changing the
// source expressions/context/expected JSON. This tests the actual pure engine.
func TestSourceExpressions(t *testing.T) {
	groups := []struct {
		name, ctx string
		cases     [][2]string
	}{
		{"literals", `{}`, [][2]string{{"1", "1"}, {"1.5", "1.5"}, {"'hi'", `"hi"`}, {`"hi"`, `"hi"`}, {"true", "true"}, {"null", "null"}}},
		{"paths", `{"a":{"b":[10,20]},"k":"v"}`, [][2]string{{"a.b[1]", "20"}, {"k", `"v"`}, {"a.missing", "null"}, {"nope.deep.path", "null"}}},
		{"comparisons_and_bools", `{"n":3,"ok":true,"s":"abc"}`, [][2]string{{"n == 3", "true"}, {"n != 4", "true"}, {"n < 5 && n > 1", "true"}, {"n > 5 || ok", "true"}, {"!ok", "false"}, {"1 == 1.0", "true"}, {"s == 'abc'", "true"}}},
		{"arithmetic", `{}`, [][2]string{{"2 + 3 * 4", "14"}, {"(2 + 3) * 4", "20"}, {"7 / 2", "3.5"}, {"7 % 3", "1"}, {"-5 + 2", "-3"}, {"'a' + 'b'", `"ab"`}, {"'n=' + 5", `"n=5"`}}},
		{"contains_and_in", `{"arr":[1,2,3],"s":"hello world","obj":{"x":1}}`, [][2]string{{"arr contains 2", "true"}, {"arr contains 9", "false"}, {"s contains 'world'", "true"}, {"2 in arr", "true"}, {"obj contains 'x'", "true"}}},
		{"functions", `{"s":"AbC","arr":[1,2],"maybe":null}`, [][2]string{{"len(s)", "3"}, {"len(arr)", "2"}, {"lower(s)", `"abc"`}, {"upper(s)", `"ABC"`}, {"default(maybe, 'fallback')", `"fallback"`}, {"default(s, 'fallback')", `"AbC"`}, {"has(s)", "true"}, {"has(maybe)", "false"}, {"int('42')", "42"}, {"not(false)", "true"}}},
	}
	for _, g := range groups {
		t.Run(g.name, func(t *testing.T) {
			for _, tc := range g.cases {
				got, e := Eval(tc[0], json.RawMessage(g.ctx))
				if e != nil || string(got) != tc[1] {
					t.Errorf("%s: %s %v; want %s", tc[0], got, e, tc[1])
				}
			}
		})
	}
}
func TestSourceTruthinessErrorsAndEdges(t *testing.T) {
	ctx := json.RawMessage(`{"empty":"","zero":0,"arr":[],"obj":{},"s":"x"}`)
	for _, s := range []string{"empty", "zero", "arr", "obj", "missing", "1 +", "@@@"} {
		if EvalBool(s, ctx) {
			t.Fatal(s)
		}
	}
	if !EvalBool("s", ctx) {
		t.Fatal("nonempty string")
	}
	for _, s := range []string{"1 / 0", "1 % 0"} {
		if _, e := Eval(s, json.RawMessage(`{}`)); e == nil {
			t.Fatal(s)
		}
	}
	for _, tc := range []struct {
		ctx, expr string
		want      bool
	}{
		{`{"output":{"passed":true,"blocking":0}}`, "output.passed == true", true},
		{`{"output":{"passed":true,"blocking":0}}`, "output.blocking == 0", true},
		{`{"output":{"passed":false,"blocking":3}}`, "output.passed == false", true},
		{`{"output":{"passed":false,"blocking":3}}`, "output.blocking == 0", false},
		{`{"output":{"passed":false,"blocking":3}}`, "output.blocking > 0", true},
	} {
		if got := EvalBool(tc.expr, json.RawMessage(tc.ctx)); got != tc.want {
			t.Fatalf("%s %t", tc.expr, got)
		}
	}
}
func TestSourceTemplating(t *testing.T) {
	ctx := json.RawMessage(`{"a":{"b":"X"},"n":2}`)
	for _, tc := range [][2]string{{"v={{a.b}} n={{ n + 1 }}", "v=X n=3"}, {"no exprs here", "no exprs here"}, {"[{{ bad + }}]", "[]"}, {"{key} kept", "{key} kept"}} {
		if got := RenderTemplate(tc[0], ctx); got != tc[1] {
			t.Fatalf("%q: %q", tc[0], got)
		}
	}
}
func TestSourceDepthAndChainLimits(t *testing.T) {
	for _, s := range []string{strings.Repeat("!", 10000) + "true", strings.Repeat("(", 10000) + "1" + strings.Repeat(")", 10000), strings.Repeat("-", 10000) + "1", strings.Repeat("len(", 10000) + "1" + strings.Repeat(")", 10000), strings.Repeat("a[", 10000) + "0" + strings.Repeat("]", 10000)} {
		if e := Validate(s); e == nil || e.Error() != "expr parse error: expression nests too deeply" {
			t.Fatalf("depth: %v", e)
		}
		if _, e := Eval(s, json.RawMessage(`{}`)); e == nil {
			t.Fatal("Eval depth")
		}
	}
	if e := Validate("1" + strings.Repeat("+1", 10000)); e == nil || e.Error() != "expr parse error: expression is too long" {
		t.Fatalf("chain: %v", e)
	}
	if !EvalBool(strings.Repeat("!", 64)+"true", json.RawMessage(`{}`)) {
		t.Fatal("allowed depth")
	}
	if got, e := Eval("((((1 + 2))))", json.RawMessage(`{}`)); e != nil || string(got) != "3" {
		t.Fatalf("modest %s %v", got, e)
	}
}

// Source implementation edges absent from its twelve declared test functions.
func TestSourceNumericKindsUnicodeAndEagerFunctions(t *testing.T) {
	for _, tc := range [][2]string{{"str(float(1))", `"1.0"`}, {"int('NaN')", "0"}, {"int('inf')", "9223372036854775807"}, {"int('-inf')", "-9223372036854775808"}, {"upper('straße')", `"STRASSE"`}, {"lower('ΟΣ')", `"ος"`}, {"len('😀é')", "2"}, {"false && (1 / 0)", "false"}, {"true || (1 / 0)", "true"}} {
		got, e := Eval(tc[0], json.RawMessage(`{}`))
		if e != nil || string(got) != tc[1] {
			t.Fatalf("%s -> %s %v; want %s", tc[0], got, e, tc[1])
		}
	}
	if _, e := Eval("default(1, 1 / 0)", json.RawMessage(`{}`)); e == nil {
		t.Fatal("function args are eagerly evaluated")
	}
	if got, _ := Eval("a[1.0]", json.RawMessage(`{"a":[10,20]}`)); string(got) != "null" {
		t.Fatalf("float index %s", got)
	}
	// json_eq coerces only the operands themselves; nested Value equality
	// compares integer payloads exactly, beyond f64's 53-bit precision.
	if EvalBool("left == right", json.RawMessage(`{"left":[9007199254740992],"right":[9007199254740993]}`)) {
		t.Fatal("nested integers lost their exact identity")
	}
	if !EvalBool("left == right", json.RawMessage(`{"left":9007199254740992,"right":9007199254740993}`)) {
		t.Fatal("top-level numeric operands must follow source f64 comparison")
	}
}
