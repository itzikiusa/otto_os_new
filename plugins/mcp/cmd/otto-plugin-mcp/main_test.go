package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestWorkerDiscoveryFrames(t *testing.T) {
	input := strings.NewReader(`{"version":1,"input":{"tools":[]}}
{"version":1,"input":{"tools":[{"name":"fixture"}]},"telemetry":{"traceparent":"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"}}
{"version":1,"input":{"tools":null}}
`)
	var stdout bytes.Buffer
	if err := serve(input, &stdout); err != nil {
		t.Fatal(err)
	}
	type frame struct {
		Version   int             `json:"version"`
		Output    json.RawMessage `json:"output"`
		Error     string          `json:"error"`
		Telemetry json.RawMessage `json:"telemetry"`
	}
	var first, second, failure frame
	decoder := json.NewDecoder(&stdout)
	for _, row := range []*frame{&first, &second, &failure} {
		if err := decoder.Decode(row); err != nil || row.Version != 1 {
			t.Fatalf("invalid worker response %+v: %v", row, err)
		}
	}
	if string(first.Output) != "[]" || first.Error != "" || first.Telemetry != nil {
		t.Fatalf("unexpected unsampled reply %+v", first)
	}
	if second.Error != "" || !bytes.Contains(second.Output, []byte(`"name":"fixture"`)) ||
		!bytes.Contains(second.Telemetry, []byte(`"outcome":"ok"`)) {
		t.Fatalf("unexpected sampled reply %+v", second)
	}
	if failure.Error == "" || failure.Output != nil || failure.Telemetry != nil {
		t.Fatalf("expected only a protocol error, got %+v", failure)
	}
}

func TestEnabledLibraryFrames(t *testing.T) {
	input := strings.NewReader(`{"version":1,"input":{"op":"enabled-library","stored":null,"defaults":["default","inactive"],"ui_known":[],"ui_tools":["ui_new"],"activation_only":["inactive"],"authorized_claims":["db_schema","db_schema"]}}
{"version":1,"input":{"op":"enabled-library","stored":[],"defaults":["default"],"ui_known":["ui_off"],"ui_tools":["ui_off","ui_new","ui_new"],"activation_only":[],"authorized_claims":[]}}
{"version":1,"input":{"op":"enabled-library","stored":["legacy","gated","legacy","db_object"],"defaults":[],"ui_known":[],"ui_tools":["ui_new"],"activation_only":["gated"],"authorized_claims":["gated","db_object"]}}
{"version":1,"input":{"op":"enabled-library","stored":[3],"defaults":[],"ui_known":[],"ui_tools":[],"activation_only":[],"authorized_claims":[]}}
{"version":1,"input":{"tools":[{"name":"old_discovery","title":null,"inputSchema":null}]}}
`)
	var stdout bytes.Buffer
	if err := serve(input, &stdout); err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(&stdout)
	for _, want := range []string{
		`["default","ui_new","db_schema"]`,
		`["ui_new"]`,
		`["legacy","legacy","db_object","ui_new","gated"]`,
		"",
		`[{"name":"old_discovery","title":null,"description":null,"input_schema":null,"annotations":{}}]`,
	} {
		var reply struct {
			Version int             `json:"version"`
			Output  json.RawMessage `json:"output"`
			Error   string          `json:"error"`
		}
		if err := decoder.Decode(&reply); err != nil {
			t.Fatal(err)
		}
		if reply.Version != 1 || (reply.Error != "") != (want == "") || string(reply.Output) != want {
			t.Fatalf("output = %s, error = %q, want %q", reply.Output, reply.Error, want)
		}
	}
}
