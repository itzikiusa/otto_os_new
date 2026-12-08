package orchestrator

import (
	"encoding/json"
	"otto/internal/serdejson"
)

// HTTP hosts must call these helpers on original raw bytes instead of binding
// through encoding/json, which checks later syntax before invoking typed hooks.
func ParseOrchestrateRequest(raw []byte) (OrchestrateRequest, *serdejson.Error) {
	schema := serdejson.Schema{Name: "OrchestrateReq", Fields: []serdejson.Field{
		{Name: "text", Kind: serdejson.String, Required: true},
		{Name: "optimize", Kind: serdejson.Bool, Default: true},
		{Name: "ai_fallback", Kind: serdejson.Bool, Default: true},
		{Name: "focused_session_id", Kind: serdejson.String, Nullable: true},
	}}
	fields, e := serdejson.Parse(raw, schema)
	if e != nil {
		return OrchestrateRequest{}, e
	}
	var out OrchestrateRequest
	for _, f := range []struct {
		name string
		dst  any
	}{{"text", &out.Text}, {"optimize", &out.Optimize}, {"ai_fallback", &out.AIFallback}, {"focused_session_id", &out.FocusedSessionID}} {
		if raw, ok := fields[f.name]; ok {
			_ = json.Unmarshal(raw, f.dst)
		}
	}
	return out, nil
}
func ParseExecutePlanRequest(raw []byte) (ExecutePlanRequest, *serdejson.Error) {
	out := ExecutePlanRequest{Plan: ActionPlan{}}
	_, e := serdejson.Parse(raw, serdejson.Schema{Name: "ExecutePlanReq", Fields: []serdejson.Field{{Name: "plan", Kind: serdejson.Array, Element: &serdejson.Field{Decode: func(remaining []byte) (int, *serdejson.Error) {
		value, n, e := parseActionPrefix(remaining)
		if e == nil {
			out.Plan = append(out.Plan, value)
		}
		return n, e
	}}, Required: true}}})
	if e != nil {
		return ExecutePlanRequest{}, e
	}
	return out, nil
}
func (r *OrchestrateRequest) UnmarshalJSON(raw []byte) error {
	out, e := ParseOrchestrateRequest(raw)
	if e != nil {
		return e
	}
	*r = out
	return nil
}
func (r *ExecutePlanRequest) UnmarshalJSON(raw []byte) error {
	out, e := ParseExecutePlanRequest(raw)
	if e != nil {
		return e
	}
	*r = out
	return nil
}
