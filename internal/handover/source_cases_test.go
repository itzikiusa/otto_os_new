package handover

import (
	"encoding/json"
	"otto/internal/sessionmodel"
	"testing"
)

func TestSourceTargetHasOneClaimUntilReleased(t *testing.T) {
	s, _, _ := fixture(t, nil)
	release, e := s.claim("target")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.claim("target"); e == nil {
		t.Fatal("second target claim admitted")
	}
	release()
	again, e := s.claim("target")
	if e != nil {
		t.Fatal(e)
	}
	again()
}
func TestSourcePlainShellMetadataIsNotReasoningAgentAuthority(t *testing.T) {
	row := sessionmodel.Session{Kind: sessionmodel.Agent, Provider: "shell", Meta: json.RawMessage(`{"nested_provider":"claude"}`)}
	if e := requireAgent(row); e == nil {
		t.Fatal("shell metadata accepted as reasoning agent")
	}
	row.Provider = "codex"
	if e := requireAgent(row); e != nil {
		t.Fatal(e)
	}
}
