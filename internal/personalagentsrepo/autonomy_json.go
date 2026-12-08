package personalagentsrepo

import (
	"bytes"
	"encoding/json"
	"otto/internal/serdejson"
)

var enforcementSchema = serdejson.Schema{Name: "RuleEnforcement", Fields: []serdejson.Field{{Name: "kind", Kind: serdejson.String, Default: true}, {Name: "terms", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.String}}}}
var ruleSchema = serdejson.Schema{Name: "AgentRule", Fields: []serdejson.Field{{Name: "id", Kind: serdejson.String, Default: true}, {Name: "text", Kind: serdejson.String, Default: true}, {Name: "enforce", Kind: serdejson.Struct, Default: true, Nullable: true, Schema: &enforcementSchema}}}
var proactiveSchema = serdejson.Schema{Name: "ProactiveConfig", Fields: []serdejson.Field{{Name: "enabled", Kind: serdejson.Bool, Default: true}, {Name: "runs_per_day", Kind: serdejson.Uint32, Default: true}, {Name: "max_minutes", Kind: serdejson.Uint32, Default: true}}}
var goalSchema = serdejson.Schema{Name: "StandingGoal", Fields: []serdejson.Field{{Name: "id", Kind: serdejson.String, Default: true}, {Name: "text", Kind: serdejson.String, Default: true}, {Name: "enabled", Kind: serdejson.Bool, Default: true}, {Name: "last_run_at", Kind: serdejson.String, Default: true, Nullable: true}}}
var personalitySchema = serdejson.Schema{Name: "AgentPersonality", Fields: []serdejson.Field{{Name: "preset", Kind: serdejson.String, Default: true}, {Name: "note", Kind: serdejson.String, Default: true}}}
var autonomySchema = serdejson.Schema{Name: "AgentAutonomy", Fields: []serdejson.Field{{Name: "proactive", Kind: serdejson.Struct, Default: true, Schema: &proactiveSchema}, {Name: "goals", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &goalSchema}}, {Name: "rules", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &ruleSchema}}, {Name: "primary", Kind: serdejson.Bool, Default: true}, {Name: "personality", Kind: serdejson.Struct, Default: true, Nullable: true, Schema: &personalitySchema}}}

func DefaultAgentAutonomy() AgentAutonomy {
	return AgentAutonomy{Proactive: ProactiveConfig{RunsPerDay: 4, MaxMinutes: 15}, Goals: []StandingGoal{}, Rules: []AgentRule{}}
}
func decodeTyped(raw []byte, schema serdejson.Schema, fields map[string]any) error {
	values, e := serdejson.Parse(raw, schema)
	if e != nil {
		return e
	}
	for k, v := range values {
		if p, ok := fields[k]; ok {
			if e := decodeMember(v, p); e != nil {
				return e
			}
		}
	}
	return nil
}

// Reuse the typed visitor for nested structs instead of Go's whole-value
// prevalidation: source IgnoredAny permits deeply nested unused fields.
func decodeMember(raw []byte, target any) error {
	switch p := target.(type) {
	case *ProactiveConfig:
		return p.UnmarshalJSON(raw)
	case **RuleEnforcement:
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			*p = nil
			return nil
		}
		v := new(RuleEnforcement)
		if e := v.UnmarshalJSON(raw); e != nil {
			return e
		}
		*p = v
		return nil
	case *[]StandingGoal:
		out := []StandingGoal{}
		e := visitStructArray(raw, goalSchema, func(b []byte) error {
			var v StandingGoal
			if e := v.UnmarshalJSON(b); e != nil {
				return e
			}
			out = append(out, v)
			return nil
		})
		if e == nil {
			*p = out
		}
		return e
	case *[]AgentRule:
		out := []AgentRule{}
		e := visitStructArray(raw, ruleSchema, func(b []byte) error {
			var v AgentRule
			if e := v.UnmarshalJSON(b); e != nil {
				return e
			}
			out = append(out, v)
			return nil
		})
		if e == nil {
			*p = out
		}
		return e
	default:
		return json.Unmarshal(raw, target)
	}
}
func visitStructArray(raw []byte, schema serdejson.Schema, visit func([]byte) error) error {
	var materialize error
	_, e := serdejson.ParseField(raw, serdejson.Field{Kind: serdejson.Array, Element: &serdejson.Field{Decode: func(b []byte) (int, *serdejson.Error) {
		_, n, e := serdejson.DecodePrefix(b, schema)
		if e == nil && materialize == nil {
			materialize = visit(b[:n])
		}
		return n, e
	}}})
	if e != nil {
		return e
	}
	return materialize
}
func (v *AgentPersonality) UnmarshalJSON(raw []byte) error {
	x := AgentPersonality{}
	e := decodeTyped(raw, personalitySchema, map[string]any{"preset": &x.Preset, "note": &x.Note})
	if e == nil {
		*v = x
	}
	return e
}
func (v *AgentAutonomy) UnmarshalJSON(raw []byte) error {
	x := DefaultAgentAutonomy()
	e := decodeTyped(raw, autonomySchema, map[string]any{"proactive": &x.Proactive, "goals": &x.Goals, "rules": &x.Rules, "primary": &x.Primary, "personality": &x.Personality})
	if e == nil {
		*v = x
	}
	return e
}
func (v *ProactiveConfig) UnmarshalJSON(raw []byte) error {
	x := ProactiveConfig{RunsPerDay: 4, MaxMinutes: 15}
	e := decodeTyped(raw, proactiveSchema, map[string]any{"enabled": &x.Enabled, "runs_per_day": &x.RunsPerDay, "max_minutes": &x.MaxMinutes})
	if e == nil {
		*v = x
	}
	return e
}
func (v *StandingGoal) UnmarshalJSON(raw []byte) error {
	x := StandingGoal{Enabled: true}
	e := decodeTyped(raw, goalSchema, map[string]any{"id": &x.ID, "text": &x.Text, "enabled": &x.Enabled, "last_run_at": &x.LastRunAt})
	if e == nil {
		*v = x
	}
	return e
}
func (v *AgentRule) UnmarshalJSON(raw []byte) error {
	x := AgentRule{}
	e := decodeTyped(raw, ruleSchema, map[string]any{"id": &x.ID, "text": &x.Text, "enforce": &x.Enforce})
	if e == nil {
		*v = x
	}
	return e
}
func (v *RuleEnforcement) UnmarshalJSON(raw []byte) error {
	x := RuleEnforcement{Terms: []string{}}
	e := decodeTyped(raw, enforcementSchema, map[string]any{"kind": &x.Kind, "terms": &x.Terms})
	if e == nil {
		*v = x
	}
	return e
}
func sourceJSON(v any) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}
func (v AgentAutonomy) MarshalJSON() ([]byte, error) {
	type plain AgentAutonomy
	if v.Goals == nil {
		v.Goals = []StandingGoal{}
	}
	if v.Rules == nil {
		v.Rules = []AgentRule{}
	}
	return sourceJSON(plain(v))
}
func (v RuleEnforcement) MarshalJSON() ([]byte, error) {
	type plain RuleEnforcement
	if v.Terms == nil {
		v.Terms = []string{}
	}
	return sourceJSON(plain(v))
}
