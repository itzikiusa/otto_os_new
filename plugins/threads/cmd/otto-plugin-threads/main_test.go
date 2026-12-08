package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestWorkerCompactsTranscriptWithoutChangingLinks(t *testing.T) {
	longCommand := strings.Repeat("x", 239) + "🙂 extra"
	longReasoning := "```go\n" + strings.Repeat("x", 600)
	req := map[string]any{
		"version":   1,
		"telemetry": map[string]string{"traceparent": "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"},
		"input": map[string]any{"items": []map[string]any{
			{"kind": "file_change", "has_detail": true},
			{"kind": "file_change", "has_detail": false},
			{"kind": "command_execution", "input": longCommand},
			{"kind": "command_execution", "input": "echo ok", "has_detail": true},
			{"kind": "reasoning", "text": longReasoning},
			{"kind": "dynamic_tool", "tool_name": "mcp__otto_thread_open", "has_detail": true},
			{"kind": "dynamic_tool", "tool_name": "ordinary", "input": strings.Repeat("a", 254)},
			{"kind": "dynamic_tool", "tool_name": "ordinary", "input": strings.Repeat("a", 255)},
			{"kind": "subagent", "has_prompt": true, "output": "\r\n \tFirst line\r\nsecond line"},
			{"kind": "subagent", "output": "\u2003Only line\u2003"},
			{"kind": "subagent", "has_prompt": true, "output": "  \r\n"},
		}},
	}
	encoded, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	var result bytes.Buffer
	if err := serve(bytes.NewReader(append(encoded, '\n')), &result); err != nil {
		t.Fatal(err)
	}
	var reply struct {
		Version   int               `json:"version"`
		Output    []json.RawMessage `json:"output"`
		Error     string            `json:"error"`
		Telemetry struct {
			Duration uint64 `json:"duration_ns"`
			Outcome  string `json:"outcome"`
		} `json:"telemetry"`
	}
	if err := json.Unmarshal(result.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if reply.Version != 1 || reply.Error != "" || reply.Telemetry.Outcome != "ok" || reply.Telemetry.Duration == 0 {
		t.Fatalf("unexpected worker response %s", result.String())
	}
	expected := []any{
		map[string]string{"kind": "file_change"},
		nil,
		map[string]string{"kind": "command_execution", "input": strings.Repeat("x", 239) + "…"},
		map[string]string{"kind": "command_execution"},
		map[string]string{"kind": "reasoning", "text": longReasoning[:560] + "\n```"},
		nil,
		nil,
		map[string]string{"kind": "dynamic_tool"},
		map[string]string{"kind": "subagent", "output": "First line"},
		nil,
		map[string]string{"kind": "subagent"},
	}
	if len(reply.Output) != len(expected) {
		t.Fatalf("got %d results, want %d", len(reply.Output), len(expected))
	}
	for i, want := range expected {
		wantJSON, err := json.Marshal(want)
		if err != nil {
			t.Fatal(err)
		}
		var got any
		if err := json.Unmarshal(reply.Output[i], &got); err != nil {
			t.Fatal(err)
		}
		gotJSON, err := json.Marshal(got)
		if err != nil || !bytes.Equal(gotJSON, wantJSON) {
			t.Errorf("item %d got %s, want %s", i, gotJSON, wantJSON)
		}
	}
}

func TestWorkerRejectsUnknownCompactionKind(t *testing.T) {
	var result bytes.Buffer
	request := "{\"version\":1,\"input\":{\"items\":[{\"kind\":\"unsupported\"}]}}\n"
	if err := serve(strings.NewReader(request), &result); err != nil {
		t.Fatal(err)
	}
	var reply struct {
		Version int    `json:"version"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal(result.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if reply.Version != 1 || reply.Error != "unsupported transcript item kind" {
		t.Fatalf("unexpected worker response %s", result.String())
	}
}
