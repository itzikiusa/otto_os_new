package uicommands

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"otto/internal/orderedjson"
	"strings"
	"testing"
)

func value(t *testing.T, raw string) any {
	t.Helper()
	v, e := orderedjson.Decode([]byte(raw))
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func TestSourceEmbeddedCatalogAndSpecs(t *testing.T) {
	version, commands, e := Parse(CatalogJSON())
	if e != nil {
		t.Fatal(e)
	}
	if version != 1 || len(commands) != 90 {
		t.Fatalf("version%d commands%d", version, len(commands))
	}
	if p := CatalogProblems(version, commands); len(p) != 0 {
		t.Fatal(p)
	}
	sum := sha256.Sum256([]byte(CatalogJSON()))
	if hex.EncodeToString(sum[:]) != sourceCatalogSHA256 {
		t.Fatal("source catalog bytes changed")
	}
	names := []string{"state", "open", "focus", "db_list_connections", "db_open_connection", "db_new_tab", "db_set_statement", "db_run_query", "db_get_result", "db_page", "db_set_view", "db_open_object", "db_explain", "db_stop", "db_export"}
	for _, n := range names {
		if Get(n) == nil {
			t.Fatal("missing " + n)
		}
	}
	for n, want := range map[string]string{"db_run_query": "db_mcp_query", "db_list_connections": "db_list_connections", "state": "presence"} {
		s := Get(n)
		if s.Headless == nil || *s.Headless != want {
			t.Fatal("headless " + n)
		}
	}
	if ByTool("ui_db_run_query") == nil || ByTool("db_run_query") != nil || IsUITool("ui_nope") {
		t.Fatal("prefix lookup")
	}
	if len(ToolNames()) != 90 {
		t.Fatal("tool names")
	}
	actual := Specs()
	if len(actual) != 90 {
		t.Fatal("specs count")
	}
	raw, err := os.ReadFile("../outward/testdata/catalog-source.json")
	if err != nil {
		t.Fatal(err)
	}
	captured, err := orderedjson.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	golden := map[string]*orderedjson.Object{}
	for _, spec := range captured.([]any) {
		o := spec.(*orderedjson.Object)
		name, _ := o.Get("name")
		golden[name.(string)] = o
	}
	for _, s := range actual {
		name, _ := s.Get("name")
		want := golden[name.(string)]
		for _, k := range []string{"name", "category", "mutating", "description", "inputSchema"} {
			x, _ := s.Get(k)
			y, _ := want.Get(k)
			if !equal(x, y) {
				t.Fatalf("%s %s differs from captured Rust emitter", name, k)
			}
		}
	}
	// Callers cannot mutate the private catalog or nested schemas.
	Get("state").InputSchema.(*orderedjson.Object).Set("poison", true)
	if _, ok := Get("state").InputSchema.(*orderedjson.Object).Get("poison"); ok {
		t.Fatal("catalog alias")
	}
}
func TestSourcePaneKey(t *testing.T) {
	for in, want := range map[string]string{"": "agents", "#/": "agents", "database": "connections", "/database/x": "connections", "brokers": "connections", "canvas/abc": "design", "plugin/foo/bar": "plugin/foo", "git/repo?x=1": "git", "kubernetes": "kubernetes", "scheduled-tasks": "scheduled-tasks", "##//plugin/foo?x": "plugin/foo"} {
		if got := PaneKey(in); got != want {
			t.Fatalf("%q got%s want%s", in, got, want)
		}
	}
}
func TestSourceValidateArgs(t *testing.T) {
	for _, tt := range []struct{ command, args, want string }{
		{"db_run_query", `{"tab_id":"t","statement":"select 1"}`, ""}, {"db_run_query", `{}`, ""}, {"db_run_query", `{"tab_id":5}`, "tab_id must be of type string"}, {"db_run_query", `{"sql":"x"}`, "unknown argument 'sql'"}, {"db_run_query", `{"row_limit":0}`, "≥"}, {"db_run_query", `{"timeout_ms":1.5}`, "integer"}, {"db_run_query", `[1]`, "object"}, {"db_set_statement", `{"tab_id":"t"}`, "missing required argument 'statement'"}, {"db_page", `{"tab_id":"t","delta":-1}`, ""}, {"db_page", `{"tab_id":"t","delta":2}`, "one of"}, {"db_open_object", `{"connection_id":"c","path":[]}`, "at least 1"}, {"db_open_object", `{"connection_id":"c","path":["a",1]}`, "path[1]"},
	} {
		e := ValidateArgs(Get(tt.command).InputSchema, value(t, tt.args))
		if tt.want == "" {
			if e != nil {
				t.Fatal(e)
			}
		} else if e == nil || !strings.Contains(e.Error(), tt.want) {
			t.Fatalf("%s %s error%v want%s", tt.command, tt.args, e, tt.want)
		}
	}
}
func TestSourceValidatorOrderKindsAndUnicode(t *testing.T) {
	for _, tt := range []struct{ schema, args, want string }{
		{`{"type":"integer"}`, `1.0`, "arguments must be of type integer"},
		{`{"type":"integer"}`, `18446744073709551615`, ""},
		{`{"type":"integer"}`, `18446744073709551616`, "arguments must be of type integer"},
		{`{"enum":[1]}`, `1.0`, "arguments must be one of: 1"},
		{`{"type":"string","minLength":2}`, `"😀"`, "arguments must be at least 2 characters"},
		{`{"type":"object","properties":{"z":{},"a":{}},"additionalProperties":false}`, `{"unknown":0}`, "unknown argument 'unknown' (accepted: z, a)"},
		{`{"type":"object","properties":{"z":{"type":"string"},"a":{"type":"string"}}}`, `{"z":1,"a":1}`, "z must be of type string"},
		{`{"type":"object","required":["z","a"]}`, `{}`, "missing required argument 'z'"},
		{`{"type":"array","maxItems":1}`, `[1,2]`, "arguments takes at most 1 item(s)"},
		{`{"type":"number","maximum":1}`, `2`, "arguments must be ≤ 1"},
		{`{"type":"unrecognized"}`, `null`, ""},
	} {
		e := ValidateArgs(value(t, tt.schema), value(t, tt.args))
		if tt.want == "" {
			if e != nil {
				t.Fatal(e)
			}
		} else if e == nil || e.Error() != tt.want {
			t.Fatalf("schema%s value%s got%v want%s", tt.schema, tt.args, e, tt.want)
		}
	}
}
func fixtureSpec(t *testing.T) Spec {
	return Spec{Name: "x", Module: "connections", Route: "database", Risk: Read, TimeoutMS: 10000, Headless: ptr("db_mcp_query"), Description: "A long enough description for the check.", InputSchema: value(t, `{"type":"object","properties":{},"additionalProperties":false}`)}
}
func ptr(s string) *string { return &s }
func TestSourceCatalogProblemRules(t *testing.T) {
	ok := fixtureSpec(t)
	if p := CatalogProblems(1, []Spec{ok}); len(p) != 0 {
		t.Fatal(p)
	}
	tests := []struct {
		needle string
		edit   func(*Spec)
	}{
		{"snake_case", func(s *Spec) { s.Name = "Bad-Name" }}, {"unknown module", func(s *Spec) { s.Module = "nowhere"; s.Route = "nowhere" }}, {"belongs to", func(s *Spec) { s.Module = "git" }}, {"no route", func(s *Spec) { s.Module = "shell"; s.Route = "git" }}, {"only allowed on a read", func(s *Spec) { s.Risk = Navigate }}, {"unknown headless", func(s *Spec) { s.Headless = ptr("rm_rf") }}, {"timeout_ms", func(s *Spec) { s.TimeoutMS = 500 }}, {"timeout_ms", func(s *Spec) { s.TimeoutMS = 999999 }}, {"description too short", func(s *Spec) { s.Description = "short" }},
		{"additionalProperties", func(s *Spec) { s.InputSchema = value(t, `{"type":"object","properties":{}}`) }}, {"type must be", func(s *Spec) {
			s.InputSchema = value(t, `{"type":"array","additionalProperties":false,"properties":{}}`)
		}}, {"required 'a'", func(s *Spec) {
			s.InputSchema = value(t, `{"type":"object","additionalProperties":false,"properties":{},"required":["a"]}`)
		}}, {"no type", func(s *Spec) {
			s.InputSchema = value(t, `{"type":"object","additionalProperties":false,"properties":{"a":{}}}`)
		}}, {"properties must", func(s *Spec) { s.InputSchema = value(t, `{"type":"object","additionalProperties":false}`) }}, {"required must", func(s *Spec) {
			s.InputSchema = value(t, `{"type":"object","additionalProperties":false,"properties":{},"required":false}`)
		}},
	}
	for _, tt := range tests {
		s := ok
		tt.edit(&s)
		if !strings.Contains(strings.Join(CatalogProblems(1, []Spec{s}), "\n"), tt.needle) {
			t.Fatal("missing rule " + tt.needle)
		}
	}
	if !strings.Contains(strings.Join(CatalogProblems(1, []Spec{ok, ok}), "\n"), "duplicate name") {
		t.Fatal("duplicate rule")
	}
	if len(CatalogProblems(2, nil)) == 0 {
		t.Fatal("version rule")
	}
}
func TestSourceCatalogStrictParsingAndRisk(t *testing.T) {
	base := `{"version":1,"commands":[{"name":"x","module":"shell","route":"","risk":"read","timeout_ms":5000,"description":"long enough description here","input_schema":{}}]}`
	for _, raw := range []string{strings.Replace(base, `"input_schema":{}`, `"input_schema":{},"surprise":1`, 1), strings.Replace(base, `"risk":"read"`, `"risk":"nuke"`, 1), strings.Replace(base, `"version":1`, `"version":1,"surprise":0`, 1), strings.Replace(base, `"version":1`, `"version":4294967296`, 1), strings.Replace(base, `"name":"x",`, "", 1)} {
		if _, _, e := Parse(raw); e == nil {
			t.Fatalf("accepted malformed catalog %s", raw)
		}
	}
	if Read.Mutating() || Navigate.Mutating() || !LocalWrite.Mutating() || !Outward.Mutating() || !Get("db_export").Risk.Mutating() {
		t.Fatal("risk mapping")
	}
}

// Serde derived structs accept sequences; trailing defaulted comments may be
// absent. This is a parser contract, although the embedded source is an object.
func TestSourceCatalogPositionalDefaults(t *testing.T) {
	version, commands, err := Parse(`[null,1,[["x","shell","","read",5000,null,"long enough description here",{}]]]`)
	if err != nil || version != 1 || len(commands) != 1 || commands[0].Name != "x" {
		t.Fatalf("positional/defaulted catalog: %d %+v %v", version, commands, err)
	}
}
