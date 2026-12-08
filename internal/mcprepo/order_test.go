package mcprepo

import (
	"context"
	"encoding/json"
	"otto/internal/mcp"
	"otto/internal/mcp/valuejson"
	"strings"
	"testing"
)

// Shaping a string forces source Value reserialization, preserving object order.
func TestSourceOrderedAuditStringShaping(t *testing.T) {
	raw := `{"z_first":"` + strings.Repeat("x", 1500) + `","a_last":"synthetic-tail"}`
	got := CapArgsJSON(raw)
	if !strings.HasPrefix(got, `{"z_first":`) || !strings.HasSuffix(got, `,"a_last":"synthetic-tail"}`) {
		t.Fatalf("audit source object order changed")
	}
}
func TestSourceOrderedAuditDocumentEdges(t *testing.T) {
	raw := `{"z_first":"` + strings.Repeat("x", 1500) + `","m_items":[` + strings.Repeat(`"synthetic-padding",`, 2000) + `"end"],"a_last":"synthetic-tail"}`
	var marker struct{ Head, Tail string }
	if err := json.Unmarshal([]byte(CapArgsJSON(raw)), &marker); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(marker.Head, `{"z_first":`) || !strings.HasSuffix(marker.Tail, `,"a_last":"synthetic-tail"}`) {
		t.Fatal("ordered shaped audit document head/tail changed")
	}
}

func TestRawPolicyRoundTripRetainsOrderAndMatchAuthority(t *testing.T) {
	store := fixture(t)
	repo := NewPolicies(store)
	var request mcp.CreatePolicyReq
	if err := json.Unmarshal([]byte(`{"name":"ordered","effect":"deny","match":{"z_extension":true,"tool":"synthetic_write","a_extension":false}}`), &request); err != nil {
		t.Fatal(err)
	}
	rule, err := repo.Create(context.Background(), mcp.NewPolicy{Name: request.Name, Enabled: request.Enabled, Priority: request.Priority, Effect: request.Effect, Match: request.MatchJSON, CreatedBy: "u"})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := valuejson.Marshal(rule.Match)
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != `{"z_extension":true,"tool":"synthetic_write","a_extension":false}` {
		t.Fatal("raw policy repository order lost")
	}
	if got := mcp.EvaluatePolicy([]mcp.PolicyRule{rule}, mcp.PolicyContext{Tool: "different"}); got.Kind != "allow" {
		t.Fatal("ordered match ignored target tool")
	}
	if got := mcp.EvaluatePolicy([]mcp.PolicyRule{rule}, mcp.PolicyContext{Tool: "synthetic_write"}); got.Kind != "deny" {
		t.Fatal("ordered match failed source deny")
	}
}
