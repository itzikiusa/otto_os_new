package main

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestWorkerFramesNamespacesNodesAndErrorsIndependently(t *testing.T) {
	const sampled = `"telemetry":{"traceparent":"00-0123456789abcdef0123456789abcdef-0123456789abcdef-01"}`
	frames := `{"version":1,"input":{"operation":"namespaces","namespaces":[{"name":"test-ns","phase":"Active","age_seconds":64}]},` + sampled + `}` + "\n" +
		`{"version":1,"input":{"operation":"secrets","items":[{}]},` + sampled + `}` + "\n" +
		`{"version":1,"input":{"operation":"nodes","nodes":[],"metrics":[]}}` + "\n"
	var output bytes.Buffer
	if err := serve(strings.NewReader(frames), &output); err != nil {
		t.Fatal(err)
	}
	decode := json.NewDecoder(&output)
	var rowsReply, errorReply, emptyReply struct {
		Version   int             `json:"version"`
		Output    json.RawMessage `json:"output"`
		Error     string          `json:"error"`
		Telemetry *struct {
			DurationNS uint64 `json:"duration_ns"`
			Outcome    string `json:"outcome"`
		} `json:"telemetry"`
	}
	if decode.Decode(&rowsReply) != nil || decode.Decode(&errorReply) != nil || decode.Decode(&emptyReply) != nil {
		t.Fatal("expected one complete reply per frame")
	}
	if rowsReply.Version != 1 || string(rowsReply.Output) != `[{"name":"test-ns","status":"Active","age_seconds":64}]` ||
		rowsReply.Telemetry == nil || rowsReply.Telemetry.Outcome != "ok" || rowsReply.Telemetry.DurationNS == 0 {
		t.Fatalf("namespace reply: %#v", rowsReply)
	}
	if errorReply.Version != 1 || errorReply.Error == "" || errorReply.Output != nil || errorReply.Telemetry == nil ||
		errorReply.Telemetry.Outcome != "error" {
		t.Fatalf("unsupported operation reply: %#v", errorReply)
	}
	if emptyReply.Version != 1 || string(emptyReply.Output) != `[]` || emptyReply.Telemetry != nil {
		t.Fatalf("empty node reply: %#v", emptyReply)
	}
}

func TestRolloutProjectionPreservesInventoryFields(t *testing.T) {
	// The first two rows use the native rollout_extras fixture's admitted fields.
	const input = `{"version":1,"input":{"operation":"rollouts","rollouts":[
		{"canary":true,"steps":4,"current_step":1,"weight":20,"desired":5,"ready":5,"updated":1,"available":5,"paused":true,"phase":"Paused","message":"CanaryPauseStep","images":["registry/checkout:7"]},
		{"blue_green":true,"desired":2,"ready":2,"updated":2,"available":2,"phase":"Healthy","images":["registry/payments:2"]},
		{"canary":true,"blue_green":true,"desired":0,"paused":true,"weight":0,"message":"","workload_kind":"Deployment","workload_name":"web","images":["first","first","second","first"]},
		{"desired":0,"phase":"Degraded","workload_kind":"Deployment"},
		{"paused":true},
		{},
		{"phase":"Progressing"},
		{"phase":"Custom","workload_name":"irrelevant"}
	]}}`
	const expected = `[
		{"status":"Paused","ready":"5/5","health":"warn","extra":{"strategy":"canary","phase":"Paused","step":"1/4","weight":"20","paused":"true","message":"CanaryPauseStep","desired":"5","updated":"1","ready":"5","available":"5"},"images":["registry/checkout:7"]},
		{"status":"Healthy","ready":"2/2","health":"ok","extra":{"strategy":"blueGreen","phase":"Healthy","paused":"false","desired":"2","updated":"2","ready":"2","available":"2"},"images":["registry/payments:2"]},
		{"status":"ScaledDown","ready":"0/0","health":"warn","extra":{"strategy":"canary","phase":"","step":"0/0","weight":"0","paused":"true","message":"","desired":"0","updated":"0","ready":"0","available":"0","workload_ref":"Deployment/web"},"images":["first","second"]},
		{"status":"Degraded","ready":"0/0","health":"bad","extra":{"strategy":"unknown","phase":"Degraded","paused":"false","desired":"0","updated":"0","ready":"0","available":"0"}},
		{"status":"Paused","ready":"0/1","health":"warn","extra":{"strategy":"unknown","phase":"","paused":"true","desired":"1","updated":"0","ready":"0","available":"0"}},
		{"status":"Unknown","ready":"0/1","health":"warn","extra":{"strategy":"unknown","phase":"","paused":"false","desired":"1","updated":"0","ready":"0","available":"0"}},
		{"status":"Progressing","ready":"0/1","health":"progressing","extra":{"strategy":"unknown","phase":"Progressing","paused":"false","desired":"1","updated":"0","ready":"0","available":"0"}},
		{"status":"Custom","ready":"0/1","health":"warn","extra":{"strategy":"unknown","phase":"Custom","paused":"false","desired":"1","updated":"0","ready":"0","available":"0"}}
	]`
	var output bytes.Buffer
	empty := `{"version":1,"input":{"operation":"rollouts","rollouts":[]}}`
	missing := `{"version":1,"input":{"operation":"rollouts"}}`
	var frame bytes.Buffer
	if err := json.Compact(&frame, []byte(input)); err != nil {
		t.Fatal(err)
	}
	frames := strings.NewReader(strings.Join([]string{frame.String(), empty, missing}, "\n"))
	if err := serve(frames, &output); err != nil {
		t.Fatal(err)
	}
	var want any
	if err := json.Unmarshal([]byte(expected), &want); err != nil {
		t.Fatal(err)
	}
	replies := json.NewDecoder(&output)
	var actual struct {
		Version int    `json:"version"`
		Output  any    `json:"output"`
		Error   string `json:"error"`
	}
	if err := replies.Decode(&actual); err != nil || actual.Version != 1 || actual.Error != "" || !reflect.DeepEqual(actual.Output, want) {
		t.Fatalf("rollouts reply: %#v, decode error: %v", actual, err)
	}
	if err := replies.Decode(&actual); err != nil || actual.Error != "" || !reflect.DeepEqual(actual.Output, []any{}) {
		t.Fatalf("empty rollouts reply: %#v, decode error: %v", actual, err)
	}
	actual.Output = nil
	if err := replies.Decode(&actual); err != nil || actual.Output != nil || actual.Error != "invalid Kubernetes projection" {
		t.Fatalf("missing rollouts reply: %#v, decode error: %v", actual, err)
	}
}
