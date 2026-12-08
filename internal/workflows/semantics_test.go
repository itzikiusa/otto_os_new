package workflows

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"
)

// Source: otto-core/src/workflows.rs defaults and RetryPolicy::clamped.
func TestSourceGraphDefaultsAndRetryClamps(t *testing.T) {
	t.Parallel()
	g, e := ParseGraph([]byte(`{"nodes":[{"id":"a","kind":"manual_trigger"}]}`))
	if e != nil {
		t.Fatal(e)
	}
	if g.Nodes[0].Name != "" || g.Nodes[0].X != 0 || g.Nodes[0].Retry != nil || string(g.Nodes[0].Params) != "null" || g.Edges == nil {
		t.Fatalf("defaults: %+v", g)
	}
	p, e := ParseRetryPolicy([]byte(`{}`))
	if e != nil || p != (RetryPolicy{Factor: 2}) {
		t.Fatalf("retry default %+v %v", p, e)
	}
	for _, factor := range []float64{0, -1, math.NaN(), math.Inf(1)} {
		got := (RetryPolicy{MaxAttempts: 99, BackoffMS: 999999, Factor: factor}).Clamped()
		if got != (RetryPolicy{MaxAttempts: 5, BackoffMS: 60000, Factor: 2}) {
			t.Fatalf("clamp %+v", got)
		}
	}
	if (RetryPolicy{Factor: 99}).Clamped().Factor != 10 {
		t.Fatal("factor upper bound")
	}
}

func TestSourceWireRejectsWrongTypesBeforeLaterSyntax(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{`{"nodes":false,"later":]}`, `{"nodes":[{"id":false,"kind":"log"}],"later":]}`} {
		_, e := ParseGraph([]byte(raw))
		if e == nil || !strings.Contains(e.Error(), "invalid type") {
			t.Fatalf("typed boundary %q: %v", raw, e)
		}
	}
	if _, e := ParseRetryPolicy([]byte(`{"max_attempts":4294967296}`)); e == nil {
		t.Fatal("uint32 overflow")
	}
	if _, e := ParseGraph([]byte(`{"nodes":[],"nodes":[]}`)); e == nil {
		t.Fatal("duplicate graph field")
	}
	if _, e := ParseGraph([]byte(`{"nodes":null}`)); e == nil {
		t.Fatal("null Vec")
	}
}

func TestSourceFloatWireSerialization(t *testing.T) {
	t.Parallel()
	n, e := ParseNode([]byte(`{"id":"a","kind":"log"}`))
	if e != nil {
		t.Fatal(e)
	}
	raw, e2 := json.Marshal(n)
	if e2 != nil || !strings.Contains(string(raw), `"x":0.0,"y":0.0`) {
		t.Fatalf("source f64 coordinates %s %v", raw, e2)
	}
	p, e := ParseRetryPolicy([]byte(`{}`))
	if e != nil {
		t.Fatal(e)
	}
	raw, e2 = json.Marshal(p)
	if e2 != nil || !strings.Contains(string(raw), `"factor":2.0`) {
		t.Fatalf("source f64 factor %s %v", raw, e2)
	}
}

func TestSourceParamsMaterializeValueRatherThanRawJSON(t *testing.T) {
	t.Parallel()
	n, e := ParseNode([]byte(`{"id":"n","kind":"transform","params":{"z":1,"a":-0,"z":2,"large":18446744073709551616}}`))
	if e != nil {
		t.Fatal(e)
	}
	if string(n.Params) != `{"z":2,"a":-0.0,"large":1.8446744073709552e+19}` {
		t.Fatalf("source Value materialization: %s", n.Params)
	}
}

// Source: workflow_engine tests topo_*, descendants_scope_*, decide_* and
// retry_consumer_receives_adopted_output_but_fresh_partial_run_uses_input.
func TestSourceGraphScopeAndBranchDecisions(t *testing.T) {
	t.Parallel()
	g := Graph{Nodes: []Node{{ID: "a"}, {ID: "b"}, {ID: "c"}}, Edges: []Edge{{ID: "ab", Source: "a", Target: "b"}, {ID: "bc", Source: "b", Target: "c"}}}
	order, e := TopologicalOrder(g)
	if e != nil || !reflect.DeepEqual(order, []string{"a", "b", "c"}) {
		t.Fatalf("topological order %v %v", order, e)
	}
	if got := ScopeSet(g, ptr("b"), false, false); len(got) != 2 || !got["b"] || !got["c"] {
		t.Fatalf("scope %v", got)
	}
	if got := ScopeSet(g, ptr("b"), true, true); got == nil || len(got) != 0 {
		t.Fatalf("adopt only %v", got)
	}
	if ScopeSet(g, nil, false, false) != nil {
		t.Fatal("whole graph must be distinguishable from empty scope")
	}
	if got := DecideNode(nil); got.Kind != DecisionRun || len(got.Sources) != 0 {
		t.Fatalf("entry %+v", got)
	}
	if got := DecideNode([]EdgeView{{Source: "a", Errored: true, EdgeActive: false}, {Source: "b", HasOutput: true, EdgeActive: true}}); got.Kind != DecisionErrorSkip {
		t.Fatalf("poison %+v", got)
	}
	if got := DecideNode([]EdgeView{{Source: "a", HasOutput: true}}); got.Kind != DecisionBranchSkip {
		t.Fatalf("branch %+v", got)
	}
	if got := DecideNode([]EdgeView{{Source: "a", HasOutput: true}, {Source: "b", HasOutput: true, EdgeActive: true}}); !reflect.DeepEqual(got.Sources, []string{"b"}) {
		t.Fatalf("join %+v", got)
	}
	outputs := map[string]json.RawMessage{"a": json.RawMessage(`{"v":1}`), "b": json.RawMessage(`2`)}
	if got := string(AssembleInput([]string{"a"}, outputs, json.RawMessage(`null`))); got != `{"v":1}` {
		t.Fatal(got)
	}
	if got := string(AssembleInput(nil, outputs, json.RawMessage(`{"run":true}`))); got != `{"run":true}` {
		t.Fatal(got)
	}
	var joined map[string]json.RawMessage
	_ = json.Unmarshal(AssembleInput([]string{"a", "b"}, outputs, nil), &joined)
	if len(joined) != 2 || string(joined["b"]) != "2" {
		t.Fatalf("fan-in %v", joined)
	}
	g.Edges = append(g.Edges, Edge{ID: "ca", Source: "c", Target: "a"})
	if _, e := TopologicalOrder(g); e == nil {
		t.Fatal("cycle")
	}
}

// Source: otto-workflows/src/retry.rs:106 and workflow_engine policy tests.
func TestSourceRetryClassificationAndNoReplayGate(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ message, class string }{
		{"API Error 529 overloaded", "provider overloaded: 529"},
		{"line 1529 failed", ""}, {"port 52901 failed", ""},
		{"rate limit exceeded", "rate limit"}, {"dup of fd: unavailable", "fd exhaustion"},
		{"RATE LİMİT exceeded", ""}, // Source uses to_ascii_lowercase, not Unicode folding.
		{"spawn /usr/bin/sandbox-exec: resource unavailable", "spawn failure"},
		{"failed to spawn subagent", ""},
	} {
		if got := RetryClass(tc.message); got != tc.class {
			t.Fatalf("%q: %q != %q", tc.message, got, tc.class)
		}
	}
	if RetryBackoff("overloaded", RetryPolicy{}, 1, 0, 42) != nil {
		t.Fatal("explicit zero must disable transient retry")
	}
	r := RetryBackoff("overloaded", RetryPolicy{MaxAttempts: 2}, 1, 2000, 42)
	if r == nil || r.SleepMS != 20042 || r.MaxAttempts != 4 {
		t.Fatalf("transient %+v", r)
	}
	if RetryBackoff("bad prompt", RetryPolicy{MaxAttempts: 2}, 3, 2000, 0) != nil {
		t.Fatal("ordinary exhausted")
	}
	if got := OutcomeError(json.RawMessage(`{"_workflow_error":"review gate failed"}`)); got == nil || *got != "review gate failed" {
		t.Fatalf("semantic gate %v", got)
	}
}

func ptr(s string) *string { return &s }
func TestSourceFanInPreservesIncomingEdgeInsertionOrder(t *testing.T) {
	t.Parallel()
	got := AssembleInput([]string{"z", "a"}, map[string]json.RawMessage{"z": json.RawMessage(`1`), "a": json.RawMessage(`2`)}, nil)
	if string(got) != `{"z":1,"a":2}` {
		t.Fatalf("fanin order: %s", got)
	}
}
