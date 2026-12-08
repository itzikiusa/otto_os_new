package main

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestDeclarativeAutomationStep(t *testing.T) {
	frame := []byte(`{"version":1,"telemetry":{"traceparent":"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"},"input":{"op":"automation-step","assertions":[{"kind":"status","op":"gte","value":"200"},{"kind":"json_path","path":"$.items[0]['odd key']","op":"exists"},{"kind":"json_path","path":"$.missing","op":"ne","value":true},{"kind":"header","path":" x-fixture ","op":"eq","value":"alpha, beta"},{"kind":"body_text","op":"contains","value":"fixture"},{"kind":"duration_ms","op":"lt","value":10},{"kind":"other"}],"extract":[{"var":"selected","path":"status"},{"var":"selected","path":"$.items[0]['odd key']"},{"var":"h","path":" header:x-fixture "},{"var":"","path":"nope"},{"var":"miss","path":"$.missing"}],"status":201,"duration_ms":7,"body":{"items":[{"odd key":null}]},"body_text":"fixture","headers":[{"key":"X-Fixture","value":"alpha"},{"key":"x-fixture","value":"beta"}]}}`)
	result := process(frame)
	if result.Error != "" {
		t.Fatal(result.Error)
	}
	if result.Telemetry == nil || result.Telemetry.Outcome != "ok" {
		t.Fatalf("missing sampled timing: %#v", result.Telemetry)
	}
	want := `{"assertions":[{"desc":"Status code is at least \"200\": got 201","passed":true,"actual":201},{"desc":"$.items[0]['odd key'] exists: got null","passed":true,"actual":null},{"desc":"$.missing does not equal true: field missing","passed":false,"actual":null},{"desc":"Header  x-fixture  equals \"alpha, beta\": got \"alpha, beta\"","passed":true,"actual":"alpha, beta"},{"desc":"Body contains \"fixture\": got \"fixture\"","passed":true,"actual":"fixture"},{"desc":"Response time (ms) is less than 10: got 7","passed":true,"actual":7},{"desc":"unknown assertion kind 'other'","passed":false,"actual":null}],"updates":{"selected":null,"h":"alpha, beta"},"misses":["Save {{miss}} from $.missing: not found"]}`
	encoded, err := json.Marshal(result.Output)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"updates":{"selected":null,"h":"alpha, beta"}`) {
		t.Fatalf("chained variable order changed: %s", encoded)
	}
	var got, expected any
	if json.Unmarshal(encoded, &got) != nil || json.Unmarshal([]byte(want), &expected) != nil || !reflect.DeepEqual(got, expected) {
		t.Fatalf("got %s", encoded)
	}
}
