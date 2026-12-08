package dbviewer

import (
	"otto/internal/core"
	"otto/internal/dbdrivers/model"
	"reflect"
	"strings"
	"testing"
)

func TestMultiRunPlaceholderSourceCorpus(t *testing.T) {
	cases := []struct {
		sql    string
		engine model.Engine
		names  []string
	}{
		{"SELECT * FROM t WHERE a = :brand AND b = {region} OR c = {{tier}} AND d = :brand", model.Mysql, []string{"brand", "region", "tier"}},
		{"SELECT x::int, 'a :b {c}', \"{{d}}\" -- :e\n/* {f} */ # :g", model.Mysql, []string{}},
		{"GET {tag}:field", model.Mysql, []string{"tag"}},
		{"GET {tag}:field", model.Redis, []string{}},
		{"HGET user:1 :field", model.Redis, []string{"field"}},
		{`db.orders.find({brand: :brand, "x": 1, nested: {a: {{v}}}})`, model.Mongodb, []string{"brand", "v"}},
		{"SELECT data #>> '{a,b}', data #> '{c}', 5 # 3 FROM t WHERE id = :id AND k = {k}", model.Postgres, []string{"id", "k"}},
		{"SELECT data #>> '{a}' FROM t WHERE id = :id", model.Mysql, []string{}},
		{"DO $$ BEGIN PERFORM :inner; END $$; SELECT $fn$ :x $fn$, $1, :outer", model.Postgres, []string{"outer"}},
		{`SELECT 'a\' || :v`, model.Postgres, []string{"v"}},
		{`SELECT E'a\' :v'`, model.Postgres, []string{}},
		{"/* a /* :b */ :c */ SELECT :d -- :e", model.Postgres, []string{"d"}},
		{"SELECT a$b$ :v, $9$ :n", model.Postgres, []string{"v", "n"}},
	}
	for _, c := range cases {
		t.Run(c.sql, func(t *testing.T) {
			if got := MultiRunPlaceholderNames(c.sql, c.engine); !reflect.DeepEqual(got, c.names) {
				t.Fatalf("names %#v want %#v", got, c.names)
			}
		})
	}
	hits := findMultiRunPlaceholders("é x={{a}}", model.Mysql)
	if len(hits) != 1 || hits[0].start != 5 || hits[0].end != 10 {
		t.Fatal("UTF-8 byte offsets", hits)
	}
	if got := SubstituteMultiRun("f(:a, {b}, {{a}}, :c)", model.Mysql, map[string]string{"a": "'xx'", "b": "7"}); got != "f('xx', 7, 'xx', :c)" {
		t.Fatal(got)
	}
	if got := SubstituteMultiRun("SELECT 'héllo', :n /* ünï */", model.Mysql, map[string]string{"n": "1"}); got != "SELECT 'héllo', 1 /* ünï */" {
		t.Fatal(got)
	}
}
func TestMultiRunTypedRenderingSourceCorpus(t *testing.T) {
	for _, v := range []string{"1", "-2", "+3.5", ".5", "6.", "1e9", "2.5E-3", " 42 "} {
		if got, e := RenderMultiRunValue("n", v, "number", true, model.Mysql); e != nil || got != strings.TrimSpace(v) {
			t.Fatal(v, got, e)
		}
	}
	for _, v := range []string{"", "abc", "1;DROP TABLE t", "0x10", "1e", "--1", "NaN", "1 2"} {
		_, e := RenderMultiRunValue("n", v, "number", true, model.Mysql)
		assertErrorKind(t, e, core.Invalid, "is not a number")
	}
	for _, c := range []struct {
		engine model.Engine
		want   string
	}{
		{model.Mysql, `'it''s \\ok'`}, {model.Clickhouse, `'it''s \\ok'`}, {model.Postgres, `'it''s \ok'`}, {model.Mongodb, `"it's \\ok"`}, {model.Redis, `"it's \\ok"`},
	} {
		got, e := RenderMultiRunValue("s", `it's \ok`, "string", true, c.engine)
		if e != nil || got != c.want {
			t.Fatal(c.engine, got, e)
		}
	}
	got, e := RenderMultiRunValue("s", "<\u2028\n\x01", "string", true, model.Mongodb)
	if e != nil || got != "\"<\u2028\\n\\u0001\"" {
		t.Fatal(got, e)
	}
	if got, _ := RenderMultiRunValue("s", `x'y`, "string", false, model.Postgres); got != `'x'y'` {
		t.Fatal(got)
	}
	if got, _ := RenderMultiRunValue("s", `x; y`, "raw", true, model.Mysql); got != `x; y` {
		t.Fatal(got)
	}
}
func TestMultiRunParameterExpansionAndLimits(t *testing.T) {
	params := []MultiRunParam{{Name: "brand", Values: []string{"1", "2"}}, {Name: "env", Values: []string{"a", "b", "c"}}}
	values := mustValue(ExpandMultiRunValues(params))
	if len(values) != 6 || MultiRunValuesLabel(values[0]) != "brand=1, env=a" || MultiRunValuesLabel(values[5]) != "brand=2, env=c" {
		t.Fatal(values)
	}
	empty := mustValue(ExpandMultiRunValues(nil))
	if len(empty) != 1 || empty[0] == nil || len(empty[0]) != 0 {
		t.Fatal(empty)
	}
	cases := []struct {
		params  []MultiRunParam
		message string
	}{
		{[]MultiRunParam{{Name: "1x", Values: []string{"a"}}}, "not a valid placeholder name"},
		{[]MultiRunParam{{Name: "a"}}, "has no values"},
		{[]MultiRunParam{{Name: "a", Values: []string{"1"}}, {Name: "a", Values: []string{"2"}}}, "listed twice"},
		{[]MultiRunParam{{Name: "a", Values: make([]string, 201)}}, "201 values (max 200)"},
		{[]MultiRunParam{{Name: "a", Values: make([]string, 20)}, {Name: "b", Values: make([]string, 20)}}, "expand to more than 200 runs"},
	}
	for _, c := range cases {
		_, e := ExpandMultiRunValues(c.params)
		assertErrorKind(t, e, core.Invalid, c.message)
	}
	values[0][0].Value = "mutated"
	if values[1][0].Value != "1" {
		t.Fatal("combinations share mutable values")
	}
	if got := multiRunClip("  héllo\n 世界  ", 3); got != "hél…" {
		t.Fatal(got)
	}
}
