package swarm

import (
	"encoding/json"
	"math"
	"testing"
)

// The pinned non-float_roundtrip Serde oracle yields the lower neighboring f64
// here; encoding/json's direct ParseFloat would produce the next f64 instead.
func TestSourceTypedRequestFloatUsesSerdeNumberBeforeGoMaterialization(t *testing.T) {
	var created CreateSwarmReq
	if e := json.Unmarshal([]byte(`{"name":"A","max_cost_usd":1000000000000000.1}`), &created); e != nil {
		t.Fatal(e)
	}
	if created.MaxCostUSD == nil || math.Float64bits(*created.MaxCostUSD) != math.Float64bits(1000000000000000.0) {
		t.Fatalf("create max_cost_usd=%v bits=%x", created.MaxCostUSD, math.Float64bits(*created.MaxCostUSD))
	}
	var updated UpdateSwarmReq
	if e := json.Unmarshal([]byte(`{"max_cost_usd":1000000000000000.1}`), &updated); e != nil {
		t.Fatal(e)
	}
	if updated.MaxCostUSD == nil || *updated.MaxCostUSD == nil || math.Float64bits(**updated.MaxCostUSD) != math.Float64bits(1000000000000000.0) {
		t.Fatal(updated.MaxCostUSD)
	}
	if e := json.Unmarshal([]byte(`{"max_cost_usd":null}`), &updated); e != nil || updated.MaxCostUSD == nil || *updated.MaxCostUSD != nil {
		t.Fatal(updated.MaxCostUSD, e)
	}
}
