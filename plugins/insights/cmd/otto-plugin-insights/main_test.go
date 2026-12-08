package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkerArchiveProtocol(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "not-generated")
	const trace = `{"traceparent":"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"}`
	var requests strings.Builder
	for _, line := range []map[string]any{
		{"version": 1, "input": map[string]any{"operation": "reports", "dir": dir}},
		{"version": 1, "telemetry": json.RawMessage(trace), "input": map[string]any{"operation": "report_status", "dir": dir, "key": "day:20261201_20261201"}},
		{"version": 1, "input": map[string]any{"operation": "report_status", "dir": dir, "key": "invalid"}},
	} {
		encoded, err := json.Marshal(line)
		if err != nil {
			t.Fatal(err)
		}
		requests.Write(encoded)
		requests.WriteByte('\n')
	}
	var output bytes.Buffer
	if err := serve(strings.NewReader(requests.String()), &output); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(output.String(), "\n"), "\n")
	if len(lines) != 3 || lines[0] != `{"version":1,"output":[]}` ||
		!strings.Contains(lines[1], `"output":{"report":null,"html_revision":null,"complete":false}`) ||
		!strings.Contains(lines[1], `"outcome":"ok"`) || lines[2] != `{"version":1,"error":"invalid report key"}` {
		t.Fatalf("unexpected worker framing: %s", output.String())
	}
}
