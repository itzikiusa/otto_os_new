package main

import (
	"encoding/json"
	"testing"
)

func TestCodexResumeWorkerWire(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input string
		want  string
	}{
		{"unpinned", `{"cwd":"/tmp/fixture","thread_id":"saved","model":null,"approval_policy":"untrusted","sandbox":"read-only"}`,
			`{"cwd":"/tmp/fixture","threadId":"saved","approvalPolicy":"untrusted","sandbox":"read-only","excludeTurns":true}`},
		{"pinned", `{"cwd":"/tmp/fixture","thread_id":"saved","model":"fixture-model","approval_policy":"on-request","sandbox":"danger-full-access"}`,
			`{"cwd":"/tmp/fixture","threadId":"saved","model":"fixture-model","approvalPolicy":"on-request","sandbox":"danger-full-access","excludeTurns":true}`},
		{"missing key", `{"cwd":"/tmp/fixture","approval_policy":"untrusted","sandbox":"read-only"}`, ""},
		{"bad policy", `{"cwd":"/tmp/fixture","thread_id":"saved","approval_policy":"bogus","sandbox":"read-only"}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			frame := []byte(`{"version":1,"input":{"codex_resume":` + tc.input + `}}`)
			result := process(frame)
			if tc.want == "" {
				if result.Error == "" || result.Output != nil {
					t.Fatalf("accepted invalid input: %+v", result)
				}
				return
			}
			actual, err := json.Marshal(result.Output)
			if err != nil || result.Error != "" || string(actual) != tc.want {
				t.Fatalf("output = %s, worker error = %q, marshal error = %v, want %s", actual, result.Error, err, tc.want)
			}
		})
	}
}
