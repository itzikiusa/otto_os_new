package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestProtocolExecutesOpenAPIExportAndSupportsOptInDiagnostics(t *testing.T) {
	fixture := `{"version":1,"input":{"collection":{"name":"Fixture"},"requests":[]}}` + "\n" +
		`{"version":1,"input":{},"telemetry":{"traceparent":"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"}}` + "\n"
	var output bytes.Buffer
	if err := serve(strings.NewReader(fixture), &output); err != nil {
		t.Fatal(err)
	}
	decode := json.NewDecoder(&output)
	var reply response
	if err := decode.Decode(&reply); err != nil {
		t.Fatal(err)
	}
	doc, _ := reply.Output.(map[string]any)
	if reply.Version != 1 || reply.Error != "" || doc["openapi"] != "3.0.3" || reply.Telemetry != nil {
		t.Fatalf("unexpected reply: %+v", reply)
	}
	reply = response{}
	if err := decode.Decode(&reply); err != nil || reply.Output != nil || reply.Error == "" || reply.Telemetry == nil ||
		reply.Telemetry.Outcome != "error" || reply.Telemetry.DurationNS == 0 {
		t.Fatalf("unexpected sampled error: %+v (%v)", reply, err)
	}
}
