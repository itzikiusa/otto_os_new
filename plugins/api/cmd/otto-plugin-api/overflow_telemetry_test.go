package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestOversizedResponseKeepsMeasuredError(t *testing.T) {
	// Default Go response encoding escapes '<' as six bytes. These request
	// frames fit the host limit, while their parsed header values do not.
	const traceparent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	large := "curl 'https://fixture.invalid/safe' -H 'X-Fixture: " + strings.Repeat("<", 3_000_000) + "'"
	small := "curl 'https://fixture.invalid/safe'"
	var input, output bytes.Buffer
	encoder := json.NewEncoder(&input)
	encoder.SetEscapeHTML(false)
	tests := []struct {
		command      string
		trace        string
		wantError    bool
		wantMeasured bool
	}{
		{large, traceparent, true, true},
		{small, traceparent, false, true},
		{large, "", true, false},
	}
	for _, test := range tests {
		frame := map[string]any{"version": protocolVersion,
			"input": map[string]string{"op": "curl-import", "curl": test.command}}
		if test.trace != "" {
			frame["telemetry"] = map[string]string{"traceparent": test.trace}
		}
		if err := encoder.Encode(frame); err != nil {
			t.Fatal(err)
		}
	}
	if err := serve(&input, &output); err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(&output)
	for index, test := range tests {
		var result response
		if err := decoder.Decode(&result); err != nil {
			t.Fatal(err)
		}
		if result.Version != protocolVersion || (result.Error != "") != test.wantError ||
			(result.Telemetry != nil) != test.wantMeasured {
			t.Fatalf("response %d: version=%d, error=%q, telemetry=%+v", index, result.Version, result.Error, result.Telemetry)
		}
		if test.wantError && (result.Error != "invalid or oversized worker response" || result.Output != nil) {
			t.Fatalf("response %d did not produce the bounded fallback", index)
		}
		if test.wantMeasured {
			wantOutcome := "ok"
			if test.wantError {
				wantOutcome = "error"
			}
			if string(result.Telemetry.Outcome) != wantOutcome || result.Telemetry.DurationNS == 0 {
				t.Fatalf("response %d did not preserve an observed %s duration: %+v", index, wantOutcome, result.Telemetry)
			}
		}
	}
}
