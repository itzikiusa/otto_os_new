package mcp

import "testing"

func policyFixture(name, effect string, match any) PolicyRule {
	return PolicyRule{Name: name, Enabled: true, Priority: 100, Match: match, Effect: effect}
}
func policyContext() PolicyContext {
	ws := "ws1"
	return PolicyContext{ServerID: "srv1", ServerName: "github", Tool: "delete_repo", RiskLabel: "dangerous", InjectionRisk: "high", Mutating: true, Direction: "outbound", CallerKind: "agent", WorkspaceID: &ws}
}

// Source policy.rs::tests: all six cases, preserving most-restrictive precedence.
func TestPolicySourceCases(t *testing.T) {
	c := policyContext()
	tests := []struct {
		name  string
		rules []PolicyRule
		ctx   PolicyContext
		kind  string
	}{
		{"no_rules_allows", nil, c, "allow"},
		{"deny_wins_over_low_priority_allow", []PolicyRule{{Name: "allow_all", Enabled: true, Effect: "allow", Match: map[string]any{}, Priority: 0}, policyFixture("deny_danger", "deny", map[string]any{"risk_label": "dangerous"})}, c, "deny"},
		{"require_approval_for_glob", []PolicyRule{policyFixture("approve_deletes", "require_approval", map[string]any{"tool_glob": "delete_*"})}, c, "require_approval"},
		{"min_injection_matches_at_or_above", []PolicyRule{policyFixture("dry_high_injection", "require_dry_run", map[string]any{"min_injection_risk": "high"})}, c, "require_dry_run"},
		{"most_restrictive_wins_among_matches", []PolicyRule{policyFixture("a", "require_dry_run", nil), policyFixture("b", "require_approval", nil), policyFixture("c", "allow", nil)}, c, "require_approval"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := EvaluatePolicy(tc.rules, tc.ctx); got.Kind != tc.kind {
				t.Fatalf("effect=%+v", got)
			}
		})
	}
	c.InjectionRisk = "medium"
	c.RiskLabel = "read"
	if got := EvaluatePolicy([]PolicyRule{policyFixture("high", "require_dry_run", map[string]any{"min_injection_risk": "high"})}, c); got.Kind != "allow" {
		t.Fatal(got)
	}
	for _, tc := range []struct {
		pattern, text string
		want          bool
	}{{"delete_*", "delete_repo", true}, {"*_url", "fetch_url", true}, {"a*b*c", "axxbyyc", true}, {"delete_*", "create_repo", false}, {"*", "", true}, {"a*a", "a", false}, {"a**c", "abc", true}, {"A*", "abc", false}, {"?", "x", false}} {
		if got := policyGlob(tc.pattern, tc.text); got != tc.want {
			t.Errorf("glob %q %q=%v", tc.pattern, tc.text, got)
		}
	}
}

func TestPolicySourceUnknownMatchAndTieSemantics(t *testing.T) {
	c := policyContext()
	for _, m := range []any{nil, []any{}, "not-object", map[string]any{"server_id": false, "tool": 42, "mutating": "true", "unknown": "ignored"}} {
		if got := EvaluatePolicy([]PolicyRule{policyFixture("malformed", "deny", m)}, c); got.Kind != "deny" {
			t.Errorf("source malformed matching changed: %+v", got)
		}
	}
	for key, value := range map[string]any{"server_id": "other", "server_name": "other", "tool": "other", "tool_glob": "read_*", "risk_label": "read", "mutating": false, "direction": "inbound", "caller_kind": "ui", "workspace_id": "other"} {
		if got := EvaluatePolicy([]PolicyRule{policyFixture("mismatch", "deny", map[string]any{key: value})}, c); got.Kind != "allow" {
			t.Errorf("key %s did not AND-match: %+v", key, got)
		}
	}
	rules := []PolicyRule{policyFixture("first", "deny", nil), policyFixture("second", "deny", nil)}
	rules[1].Priority = -1000
	if got := EvaluatePolicy(rules, c); got.Reason != "policy 'first'" {
		t.Fatal(got)
	}
	empty := ""
	rules[0].Reason = &empty
	if got := EvaluatePolicy(rules, c); got.Reason != "" {
		t.Fatalf("explicit empty reason lost: %+v", got)
	}
	rules[0].Enabled = false
	if got := EvaluatePolicy(rules, c); got.Reason != "policy 'second'" {
		t.Fatal(got)
	}
	if got := EvaluatePolicy([]PolicyRule{policyFixture("future", "unknown", nil)}, c); got.Kind != "allow" {
		t.Fatal(got)
	}
	c.InjectionRisk = "future"
	if got := EvaluatePolicy([]PolicyRule{policyFixture("future", "deny", map[string]any{"min_injection_risk": "future"})}, c); got.Kind != "deny" {
		t.Fatal("unknown injection must rank medium", got)
	}
	c.InjectionRisk = "low"
	if got := EvaluatePolicy([]PolicyRule{policyFixture("future", "deny", map[string]any{"min_injection_risk": "future"})}, c); got.Kind != "allow" {
		t.Fatal(got)
	}
	c.WorkspaceID = nil
	if got := EvaluatePolicy([]PolicyRule{policyFixture("ws", "deny", map[string]any{"workspace_id": "ws1"})}, c); got.Kind != "allow" {
		t.Fatal(got)
	}
}
