package automation

import "otto/internal/orderedjson"

// Reuse the shared source Value serializer for explicitly typed f64 fields.
// encoding/json formats 2.0 as 2 and rejects nonfinite floats; serde emits 2.0
// and null. Existing struct field order is retained by the ordered object.
func goalFloatWire(safe any, key string, value any) ([]byte, error) {
	raw, e := sourceJSON(safe)
	if e != nil {
		return nil, e
	}
	v, e := orderedjson.Decode(raw)
	if e != nil {
		return nil, e
	}
	v.(*orderedjson.Object).Set(key, value)
	return orderedjson.Marshal(v)
}
func (v GoalLoopLimits) MarshalJSON() ([]byte, error) {
	type plain GoalLoopLimits
	p := plain(v)
	p.MaxCostUSD = nil
	var value any
	if v.MaxCostUSD != nil {
		value = *v.MaxCostUSD
	}
	return goalFloatWire(p, "max_cost_usd", value)
}
func (v GoalLoop) MarshalJSON() ([]byte, error) {
	type plain GoalLoop
	p := plain(v)
	p.CostUSD = 0
	return goalFloatWire(p, "cost_usd", v.CostUSD)
}
