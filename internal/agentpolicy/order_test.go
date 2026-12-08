package agentpolicy

import (
	"otto/internal/mcp/valuejson"
	"testing"
)

// Source find_sensitive walks serde_json preserve_order object insertion order.
func TestSourceOrderedSensitiveFieldReason(t *testing.T) {
	args, err := valuejson.DecodeOrdered([]byte(`{"z_secret":"synthetic","a_password":"synthetic"}`))
	if err != nil {
		t.Fatal(err)
	}
	got := SensitiveReason("create_issue", args)
	want := "otto.create_issue looks like an account / credential / sharing change (argument `z_secret`)"
	if got == nil || *got != want {
		t.Fatalf("first source field reason=%v want %q", got, want)
	}
}

func TestOrderedSharingDestinationStillForcesApproval(t *testing.T) {
	args, err := valuejson.DecodeOrdered([]byte(`{"destination":{"type":"slack"}}`))
	if err != nil {
		t.Fatal(err)
	}
	got := SensitiveReason("create_scheduled_task", args)
	if got == nil || *got != "otto.create_scheduled_task shares its reports to a slack destination" {
		t.Fatal("ordered destination bypassed source sensitivity")
	}
}
