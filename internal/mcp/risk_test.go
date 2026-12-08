package mcp

import "testing"

// All six source risk.rs test themes, plus annotation precedence and malformed
// annotation values. These are source labeling rules, not authorization grants.
func TestSourceToolRiskLabels(t *testing.T) {
	for _, tc := range []struct {
		name, description string
		annotations       any
		risk, injection   string
		mutating          bool
	}{
		{"get_weather", "returns the forecast", map[string]any{"readOnlyHint": true}, "read", "low", false},
		{"cleanup", "", map[string]any{"destructiveHint": true}, "dangerous", "medium", true},
		{"delete_record", "", map[string]any{}, "dangerous", "medium", true},
		{"call_api", "", map[string]any{"readOnlyHint": true, "openWorldHint": true}, "read", "high", false},
		{"fetch_url", "download a web page", map[string]any{"readOnlyHint": true}, "read", "medium", false},
		{"frobnicate", "", map[string]any{}, "write", "medium", true},
		{"DROP_TABLE", "", map[string]any{"readOnlyHint": true}, "dangerous", "low", true},
		{"get_record", "DELETE a record", map[string]any{"readOnlyHint": true}, "dangerous", "low", true},
		{"set_value", "", map[string]any{"readOnlyHint": true}, "read", "low", false},
		{"get_value", "", map[string]any{"readOnlyHint": false}, "write", "medium", true},
		{"get_value", "", map[string]any{"readOnlyHint": "true", "supportsDryRun": true}, "write", "medium", true},
		{"get_value", "", []any{true}, "write", "medium", true},
	} {
		t.Run(tc.name+tc.description, func(t *testing.T) {
			got := LabelTool(tc.name, tc.description, tc.annotations)
			if got.RiskLabel != tc.risk || got.InjectionRisk != tc.injection || got.Mutating != tc.mutating || got.SupportsDryRun {
				t.Fatalf("labels=%+v want %s/%s mutating=%v; dry run must be local", got, tc.risk, tc.injection, tc.mutating)
			}
		})
	}
}
