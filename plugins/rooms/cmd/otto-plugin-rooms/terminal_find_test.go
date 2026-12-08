package main

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestTerminalSearchWorkerStateAndMeasurement(t *testing.T) {
	const trace = "00-11111111111111111111111111111111-2222222222222222-01"
	const prepare = `{"version":1,"id":2,"operation":"prepare","scrollback":"SGVsbG8=",`
	input := strings.Join([]string{
		`{"version":1,"id":1,"operation":"search","query":"hello"}`,
		prepare + `"telemetry":{"traceparent":"` + trace + `"}}`,
		`{"version":1,"id":3,"operation":"search","query":"HELLO"}`,
		`{"version":1,"id":4,"operation":"search","query":"unsupported: ø","telemetry":{"traceparent":"` + trace + `"}}`,
		prepare + `"telemetry":{"traceparent":"` + trace + `"}}`,
	}, "\n")
	var output bytes.Buffer
	if err := serveTerminalSearch(strings.NewReader(input), &output); err != nil {
		t.Fatal(err)
	}
	var replies []terminalResponse
	for _, line := range strings.Split(strings.TrimSpace(output.String()), "\n") {
		var reply terminalResponse
		if err := json.Unmarshal([]byte(line), &reply); err != nil {
			t.Fatal(err)
		}
		replies = append(replies, reply)
	}
	if len(replies) != 5 || replies[0].Error == nil ||
		replies[1].Output != float64(1) || replies[1].Telemetry == nil || replies[1].Telemetry.Outcome != "ok" ||
		!reflect.DeepEqual(replies[2].Output, []any{map[string]any{"line": float64(0), "text": "Hello"}}) ||
		replies[2].Telemetry != nil || replies[3].Error == nil || replies[3].Telemetry == nil ||
		replies[3].Telemetry.Outcome != "error" || replies[4].Error == nil {
		t.Fatalf("unexpected terminal protocol sequence: %s", output.String())
	}
	if strings.Contains(output.String(), trace) || strings.Contains(output.String(), "unsupported:") {
		t.Fatal("worker echoed telemetry context or query in an error")
	}
}
