package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestRedisWorkerPreservesTypedInvalidResult(t *testing.T) {
	input := strings.NewReader(`{"version":1,"id":7,"operation":"run","config":{"host":"127.0.0.1","port":6379,"tls":{"mode":"disabled"},"params":{}},"query":{"statement":"SUBSCRIBE sample"},"telemetry":{"traceparent":"00-12345678901234567890123456789012-1234567890123456-01"}}` + "\n")
	var output bytes.Buffer
	if err := serveRedisDriver(input, &output); err != nil {
		t.Fatal(err)
	}
	var response struct {
		Version   int    `json:"version"`
		ID        uint64 `json:"id"`
		Telemetry struct {
			DurationNS uint64 `json:"duration_ns"`
			Outcome    string `json:"outcome"`
		} `json:"telemetry"`
		Error struct {
			Code   string `json:"code"`
			Detail string `json:"detail"`
		} `json:"error"`
	}
	if err := json.Unmarshal(output.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Version != 1 || response.ID != 7 || response.Error.Code != "invalid" || !strings.Contains(response.Error.Detail, "SUBSCRIBE") {
		t.Fatalf("unexpected typed response: %+v", response)
	}
	if response.Telemetry.DurationNS == 0 || response.Telemetry.Outcome != "error" {
		t.Fatalf("missing worker telemetry: %+v", response.Telemetry)
	}
}

func TestPlanWorkerReportsSampledTimingWithoutChangingItsOutput(t *testing.T) {
	const input = `{"engine":"postgres","format":"json","plan":[{"Plan":{"Node Type":"Seq Scan","Relation Name":"fixture"}}]}`
	plain := process([]byte(`{"version":1,"input":` + input + `}`))
	sampled := process([]byte(`{"version":1,"input":` + input + `,"telemetry":{"traceparent":"00-12345678901234567890123456789012-1234567890123456-01"}}`))
	if plain.Error != "" || sampled.Error != "" || plain.Telemetry != nil || sampled.Telemetry == nil || sampled.Telemetry.Outcome != "ok" {
		t.Fatalf("unexpected plan responses: plain=%+v sampled=%+v", plain, sampled)
	}
	want, err := json.Marshal(plain.Output)
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(sampled.Output)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("sampling changed plan output: %s != %s", got, want)
	}
}
