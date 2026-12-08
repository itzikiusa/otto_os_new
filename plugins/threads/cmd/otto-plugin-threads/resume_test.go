package main

import (
	"encoding/json"
	"testing"
)

func TestClaudeResumeDecision(t *testing.T) {
	for _, tc := range []struct {
		name       string
		diagnostic string
		want       string
	}{
		{"transient", "the agent process exited (code 1): api error: connection error.", `{"action":"retry"}`},
		{"missing conversation", "no conversation found with session id: fixture", `{"action":"skip_retry","missing_at":0}`},
		{"missing session", "前: session not found", `{"action":"skip_retry","missing_at":5}`},
		{"no such session", "error: no such session", `{"action":"skip_retry","missing_at":7}`},
		{"other failure", "the agent process exited (a signal)", `{"action":"retry"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			frame, err := json.Marshal(map[string]any{
				"version": 1,
				"input":   map[string]any{"claude_resume": map[string]string{"diagnostic": tc.diagnostic}},
			})
			if err != nil {
				t.Fatal(err)
			}
			reply := process(frame)
			got, err := json.Marshal(reply.Output)
			if err != nil || reply.Error != "" || string(got) != tc.want {
				t.Fatalf("output = %s, worker error = %q, marshal error = %v, want %s", got, reply.Error, err, tc.want)
			}
		})
	}
}

func TestClaudeResumeRejectsInvalidInput(t *testing.T) {
	for _, frame := range []string{
		`{"version":1,"input":{"claude_resume":{}}}`,
		`{"version":1,"input":{"claude_resume":{"diagnostic":"ok"},"items":[{"kind":"file_change","has_detail":true}]}}`,
	} {
		if reply := process([]byte(frame)); reply.Error == "" || reply.Output != nil {
			t.Fatalf("accepted invalid request: %+v", reply)
		}
	}
}
