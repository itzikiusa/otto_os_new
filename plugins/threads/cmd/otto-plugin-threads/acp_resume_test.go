package main

import (
	"encoding/json"
	"testing"
)

func TestACPResumeAddressWire(t *testing.T) {
	accepted := process([]byte(`{"version":1,"input":{"acp_resume_address":{"cwd":"/tmp/w","session_id":"saved"}}}`))
	got, err := json.Marshal(accepted.Output)
	if err != nil || accepted.Error != "" || string(got) != `{"cwd":"/tmp/w","sessionId":"saved"}` {
		t.Fatalf("output = %s, worker error = %q, marshal error = %v", got, accepted.Error, err)
	}
	for _, input := range []string{
		`{"acp_resume_address":{"cwd":"/tmp/w"}}`,
		`{"acp_resume_address":{"cwd":"/tmp/w","session_id":"saved"},"items":[{"kind":"reasoning"}]}`,
	} {
		rejected := process([]byte(`{"version":1,"input":` + input + `}`))
		if rejected.Error == "" || rejected.Output != nil {
			t.Fatalf("accepted invalid input: %+v", rejected)
		}
	}
}
