package serdejson

import "testing"

// Exact source OrchestrateReq positional default visitor, actual Rust oracle
// orchestrator-0240: defaulted slots are visited before the missing Option slot.
func TestSequenceMissingLengthIncludesVisitedDefaults(t *testing.T) {
	_, e := Parse([]byte(`["x"]`), Schema{Name: "OrchestrateReq", Fields: []Field{
		{Name: "text", Kind: String, Required: true},
		{Name: "optimize", Kind: Bool, Default: true},
		{Name: "ai_fallback", Kind: Bool, Default: true},
		{Name: "focused_session_id", Kind: String, Nullable: true},
	}})
	if e == nil || e.Error() != "invalid length 3, expected struct OrchestrateReq with 4 elements at line 1 column 5" || e.Category != Data {
		t.Fatal(e)
	}
}

func TestSingleFieldSequenceLengthUsesSourceSingular(t *testing.T) {
	_, e := Parse([]byte(`[]`), Schema{Name: "ExecutePlanReq", Fields: []Field{{Name: "plan", Kind: Array, Required: true, Element: &Field{Kind: Value}}}})
	if e == nil || e.Error() != "invalid length 0, expected struct ExecutePlanReq with 1 element at line 1 column 2" {
		t.Fatal(e)
	}
}
