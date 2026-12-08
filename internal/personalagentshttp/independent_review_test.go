package personalagentshttp

import (
	"context"
	"encoding/json"
	"otto/internal/personalagentsrepo"
	"otto/internal/workspaces"
	"testing"
)

// Source personal_agents.rs:298 compares parsed serde_json::Value, whose
// numeric f64 equality ignores decimal spelling (serde_json1.0.151 number.rs38).
// An Editor submitting the identical delivery value must not need ownership.
func TestReviewDeliveryNumericValueEqualityDoesNotRequireOwner(t *testing.T) {
	f := httpFixtureNew(t)
	_, editor := f.member(t, "review-delivery-editor", workspaces.Editor)
	raw := json.RawMessage(`{"type":"none","metric":1.0}`)
	if _, e := personalagentsrepo.New(f.store).Update(context.Background(), f.agent.ID, personalagentsrepo.PersonalAgentPatch{Delivery: &raw}); e != nil {
		t.Fatal(e)
	}
	base := "/api/v1/personal-agents/" + f.agent.ID
	for _, number := range []string{"1.00", "1e0"} {
		response := f.call(t, "PATCH", base, `{"delivery":{"type":"none","metric":`+number+`}}`, editor)
		if response.Code != 200 {
			t.Fatalf("equivalent source Value numeric %s requires ownership: status%d", number, response.Code)
		}
	}
	// Preserve the real source boundary: integer1 differs from f64 1.0, and a
	// different f64 is an actual owner-only delivery change.
	expect(t, f.call(t, "PATCH", base, `{"delivery":{"type":"none","metric":1}}`, editor), 403)
	expect(t, f.call(t, "PATCH", base, `{"delivery":{"type":"none","metric":2.0}}`, editor), 403)
}

// Source autonomy.rs:262 uses Option<u64>; Serde URL form scalar parsing uses
// Rust u64::from_str, accepting a leading '+' once percent-decoded. Go's
// strconv.ParseUint does not accept that sign without source adaptation.
func TestReviewActivityUnsignedQueryAcceptsSourceLeadingPlus(t *testing.T) {
	f := httpFixtureNew(t)
	base := "/api/v1/personal-agents/" + f.agent.ID + "/activity"
	for _, value := range []string{"%2B5", "%2B18446744073709551615"} {
		response := f.call(t, "GET", base+"?after_seq="+value+"&runs=false", "", f.token)
		if response.Code != 200 {
			t.Fatalf("source unsigned leading plus rejected: status%d", response.Code)
		}
	}
	expect(t, f.call(t, "GET", base+"?after_seq=-1", "", f.token), 400)
	expect(t, f.call(t, "GET", base+"?after_seq=%2B18446744073709551616", "", f.token), 400)
}
