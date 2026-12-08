package agentpolicy

import (
	"bytes"
	"encoding/json"
	"otto/internal/serdejson"
)

var enforcementSchema = serdejson.Schema{Name: "RuleEnforcement", Fields: []serdejson.Field{{Name: "kind", Kind: serdejson.String, Default: true}, {Name: "terms", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.String}}}}
var ruleSchema = serdejson.Schema{Name: "AgentRule", Fields: []serdejson.Field{{Name: "id", Kind: serdejson.String, Default: true}, {Name: "text", Kind: serdejson.String, Default: true}, {Name: "enforce", Kind: serdejson.Struct, Default: true, Nullable: true, Schema: &enforcementSchema}}}
var proactiveSchema = serdejson.Schema{Name: "ProactiveConfig", Fields: []serdejson.Field{{Name: "enabled", Kind: serdejson.Bool, Default: true}, {Name: "runs_per_day", Kind: serdejson.Uint32, Default: true}, {Name: "max_minutes", Kind: serdejson.Uint32, Default: true}}}
var goalSchema = serdejson.Schema{Name: "StandingGoal", Fields: []serdejson.Field{{Name: "id", Kind: serdejson.String, Default: true}, {Name: "text", Kind: serdejson.String, Default: true}, {Name: "enabled", Kind: serdejson.Bool, Default: true}, {Name: "last_run_at", Kind: serdejson.String, Default: true, Nullable: true}}}
var autonomySchema = serdejson.Schema{Name: "AgentAutonomy", Fields: []serdejson.Field{{Name: "proactive", Kind: serdejson.Struct, Default: true, Schema: &proactiveSchema}, {Name: "goals", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &goalSchema}}, {Name: "rules", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &ruleSchema}}, {Name: "primary", Kind: serdejson.Bool, Default: true}}}

// The source deserializes the WHOLE autonomy config and falls back to defaults
// on any malformed typed field, including ignored-for-policy goals/proactive.
func parseAutonomyRules(raw []byte) []Rule {
	out := []Rule{}
	fields, err := serdejson.Parse(raw, autonomySchema)
	if err != nil {
		return out
	}
	rules, ok := fields["rules"]
	if !ok {
		return out
	}
	var entries []json.RawMessage
	if json.Unmarshal(rules, &entries) != nil {
		return out
	}
	for _, entry := range entries {
		fields, err := serdejson.Parse(entry, ruleSchema)
		if err != nil {
			return []Rule{}
		}
		rule := Rule{}
		if raw, ok := fields["id"]; ok {
			_ = json.Unmarshal(raw, &rule.ID)
		}
		if raw, ok := fields["text"]; ok {
			_ = json.Unmarshal(raw, &rule.Text)
		}
		if raw, ok := fields["enforce"]; ok && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			fields, err := serdejson.Parse(raw, enforcementSchema)
			if err != nil {
				return []Rule{}
			}
			enforcement := &Enforcement{Terms: []string{}}
			if raw, ok := fields["kind"]; ok {
				_ = json.Unmarshal(raw, &enforcement.Kind)
			}
			if raw, ok := fields["terms"]; ok {
				_ = json.Unmarshal(raw, &enforcement.Terms)
			}
			rule.Enforce = enforcement
		}
		out = append(out, rule)
	}
	return out
}
