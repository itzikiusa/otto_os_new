package workflows

import (
	"strings"
	"testing"
)

// Source: validation.rs's two exact graph cases.
func TestSourceValidationRejectsStructureAndExpressions(t *testing.T) {
	t.Parallel()
	g, e := ParseGraph([]byte(`{"nodes":[{"id":"a","kind":"http_request"},{"id":"b","kind":"condition","params":{"expr":"input.x =="}}],"edges":[{"id":"ab","source":"a","target":"b"},{"id":"ba","source":"b","target":"a"},{"id":"missing","source":"a","target":"no"}]}`))
	if e != nil {
		t.Fatal(e)
	}
	issues := Validate(g)
	for _, expected := range []string{"url", "Invalid expr", "cycle", "missing"} {
		found := false
		for _, i := range issues {
			found = found || strings.Contains(i.Message, expected)
		}
		if !found {
			t.Fatalf("missing %s: %+v", expected, issues)
		}
	}
	if e := EnsureValid(g); e == nil {
		t.Fatal("invalid graph permitted")
	}
}
func TestSourceValidationDynamicValuesAndBoundedLoops(t *testing.T) {
	t.Parallel()
	g, e := ParseGraph([]byte(`{"nodes":[{"id":"loop","kind":"loop","params":{"until":"last.passed == true","steps":[{"kind":"api_run","params":{"url":"{{endpoint}}"}}]}}],"edges":[]}`))
	if e != nil {
		t.Fatal(e)
	}
	if got := Validate(g); len(got) != 0 {
		t.Fatalf("dynamic literal source graph %+v", got)
	}
}

func TestSourceValidationMissingIDsNestedLoopAndInnerType(t *testing.T) {
	t.Parallel()
	if got := Validate(Graph{}); len(got) != 1 || got[0].Field != "nodes" {
		t.Fatalf("empty %+v", got)
	}
	for _, tc := range []struct{ raw, want string }{
		{`{"nodes":[{"id":"a","kind":"bogus"}]}`, "Unsupported step kind 'bogus'."},
		{`{"nodes":[{"id":"a","kind":"loop","params":{"steps":[]}}]}`, "Add at least one inner step"},
		{`{"nodes":[{"id":"a","kind":"loop","params":{"steps":[{"kind":"loop"}]}}]}`, "Nested loops are not supported"},
		{`{"nodes":[{"id":"a","kind":"loop","params":{"steps":[3]}}]}`, "Inner step 1 is invalid: invalid type: integer `3`, expected struct WorkflowNode"},
	} {
		g, e := ParseGraph([]byte(tc.raw))
		if e != nil {
			t.Fatal(e)
		}
		issues := Validate(g)
		found := false
		for _, i := range issues {
			found = found || strings.Contains(i.Message, tc.want)
		}
		if !found {
			t.Fatalf("%s: %+v", tc.raw, issues)
		}
	}
}
