package workflows

import (
	"bufio"
	"encoding/json"
	"os"
	"otto/internal/orderedjson"
	"strings"
	"testing"
)

func TestActualSourceCatalogAndTemplateWire(t *testing.T) {
	t.Parallel()
	f, e := os.Open("testdata/pure-oracle-output.jsonl")
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	scan := bufio.NewScanner(f)
	scan.Buffer(make([]byte, 4096), 1024*1024)
	for i, value := range []any{Catalog(), Templates()} {
		if !scan.Scan() {
			t.Fatal("missing captured source data", scan.Err())
		}
		var source struct{ Value json.RawMessage }
		if e := json.Unmarshal(scan.Bytes(), &source); e != nil {
			t.Fatal(e)
		}
		got, e := orderedjson.Marshal(value)
		if e != nil || string(got) != string(source.Value) {
			t.Fatalf("actual source data row %d wire mismatch (got %d bytes, source %d): %v", i, len(got), len(source.Value), e)
		}
	}
}

// Source: catalog.rs's three named tests plus actual declared metadata and
// warn-only validation behavior; source node output mismatch stays visible.
func TestSourceCatalogAndOutputSchemas(t *testing.T) {
	t.Parallel()
	c := Catalog()
	if len(c) != 26 || c[0].Kind != "manual_trigger" || c[len(c)-1].Kind != "self_improve" {
		t.Fatalf("catalog %v", c)
	}
	for _, kind := range []string{"agent_prompt", "game_engine", "prepare_context"} {
		if !KnownKind(kind) {
			t.Fatal(kind)
		}
	}
	if KnownKind("nope") {
		t.Fatal("unsupported kind")
	}
	for _, kind := range []string{"log", "delay", "manual_trigger", "transform", "nope"} {
		if OutputSchema(kind) != nil {
			t.Fatalf("source schema-free kind %s", kind)
		}
	}
	var prepare struct {
		Fields map[string]string `json:"fields"`
	}
	if e := json.Unmarshal(OutputSchema("prepare_context"), &prepare); e != nil || prepare.Fields["jira"] != "object" {
		t.Fatalf("prepare schema %v %v", prepare, e)
	}
	for _, n := range c {
		if n.Kind == "review_run" {
			if !strings.Contains(string(n.ParamsSchema), `"fan_out"`) || !strings.Contains(string(n.ParamsSchema), `"orchestrator"`) {
				t.Fatalf("mode schema %s", n.ParamsSchema)
			}
		}
	}
	if got := ValidateNodeOutput("agent_prompt", json.RawMessage(`false`)); len(got) != 1 || got[0] != "agent_prompt: expected an object output" {
		t.Fatalf("nonobject %v", got)
	}
	if got := ValidateNodeOutput("agent_prompt", json.RawMessage(`{"reply":null,"working_directory":null}`)); len(got) != 0 {
		t.Fatalf("null values accepted %v", got)
	}
	got := ValidateNodeOutput("agent_prompt", json.RawMessage(`{"reply":1}`))
	if len(got) != 2 || got[0] != "agent_prompt: output field 'reply' is not string" || got[1] != "agent_prompt: missing output field 'working_directory'" {
		t.Fatalf("warnings %v", got)
	}
	if got := ValidateNodeOutput("unknown", json.RawMessage(`false`)); len(got) != 0 {
		t.Fatalf("undeclared schema %v", got)
	}
}

func TestSourceTemplateIDsAndLiteralGraphs(t *testing.T) {
	t.Parallel()
	all := Templates()
	want := []string{"write-tests", "implement-feature", "po-lifecycle", "ui-test-authoring", "api-acceptance-test-authoring", "game-slots", "game-crash", "game-scratch"}
	if len(all) != len(want) {
		t.Fatalf("template count %d", len(all))
	}
	for i, v := range all {
		if v.ID != want[i] || len(v.Graph.Nodes) == 0 || len(v.Graph.Edges) == 0 {
			t.Fatalf("template %d: %+v", i, v)
		}
	}
	// Callers edit returned graphs; later requests must receive pristine data.
	all[0].Graph.Nodes[0].Kind = "changed"
	if Templates()[0].Graph.Nodes[0].Kind != "manual_trigger" {
		t.Fatal("shared mutable template")
	}
}
