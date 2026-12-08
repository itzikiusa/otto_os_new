package mcp

import (
	"strings"
	"testing"
)

func autoRule(id, scope, kind, target string) AutoApproveRule {
	r := AutoApproveRule{ID: id, Name: id, Enabled: true, Scope: scope, TargetKind: kind, Target: target}
	ws, sess := "ws1", "s1"
	if scope == "workspace" {
		r.WorkspaceID = &ws
	}
	if scope == "session" {
		r.SessionID = &sess
	}
	return r
}
func autoCall(tool, category string) AutoApproveCall {
	ws, sess := "ws1", "s1"
	return AutoApproveCall{Tool: tool, Category: &category, WorkspaceID: &ws, SessionID: &sess}
}

// Source auto_approve.rs::tests: seven source behaviors plus first-equal tie.
func TestAutoApproveSourceCases(t *testing.T) {
	c := autoCall("create_pr", "Git")
	t.Run("no_rules_no_auto_approval", func(t *testing.T) {
		if ResolveAutoApprove(nil, c) != nil {
			t.Fatal("empty rules covered")
		}
	})
	t.Run("tool_and_category_rules_cover", func(t *testing.T) {
		rules := []AutoApproveRule{autoRule("t", "global", "tool", "create_pr")}
		if r := ResolveAutoApprove(rules, c); r == nil || r.ID != "t" {
			t.Fatal(r)
		}
		if ResolveAutoApprove(rules, autoCall("comment_pr", "Git")) != nil {
			t.Fatal("wrong tool covered")
		}
		rules = []AutoApproveRule{autoRule("c", "global", "category", "Git")}
		if r := ResolveAutoApprove(rules, autoCall("comment_pr", "Git")); r == nil || r.ID != "c" {
			t.Fatal(r)
		}
		if ResolveAutoApprove(rules, autoCall("comment_issue", "Issues")) != nil {
			t.Fatal("wrong category covered")
		}
	})
	t.Run("scope_must_match_the_call", func(t *testing.T) {
		rules := []AutoApproveRule{autoRule("w", "workspace", "tool", "create_pr"), autoRule("s", "session", "tool", "create_pr")}
		other := autoCall("create_pr", "Git")
		ws, sess := "ws2", "s2"
		other.WorkspaceID = &ws
		other.SessionID = &sess
		if ResolveAutoApprove(rules, other) != nil {
			t.Fatal("wrong scope covered")
		}
		other.WorkspaceID = nil
		other.SessionID = nil
		if ResolveAutoApprove(rules, other) != nil {
			t.Fatal("unscoped call covered")
		}
		rules[0].WorkspaceID = nil
		rules[1].SessionID = nil
		if ResolveAutoApprove(rules, other) != nil {
			t.Fatal("nil rule scope covered")
		}
	})
	t.Run("disabled_and_unknown_rules_never_cover", func(t *testing.T) {
		off := autoRule("off", "global", "tool", "create_pr")
		off.Enabled = false
		if ResolveAutoApprove([]AutoApproveRule{off, autoRule("odd", "planet", "tool", "create_pr"), autoRule("kind", "global", "glob", "create_pr")}, c) != nil {
			t.Fatal("invalid rules covered")
		}
	})
	t.Run("irreversible_needs_a_per_tool_rule_with_second_toggle", func(t *testing.T) {
		c := autoCall("merge_pr", "Git")
		c.Irreversible = true
		cat := autoRule("cat", "global", "category", "Git")
		flagged := cat
		flagged.AllowIrreversible = true
		tool := autoRule("tool", "global", "tool", "merge_pr")
		if ResolveAutoApprove([]AutoApproveRule{cat, flagged, tool}, c) != nil {
			t.Fatal("missing explicit per-tool irreversible toggle")
		}
		tool.AllowIrreversible = true
		if r := ResolveAutoApprove([]AutoApproveRule{cat, tool}, c); r == nil || r.ID != "tool" {
			t.Fatal(r)
		}
	})
	t.Run("most_specific_rule_is_the_one_recorded", func(t *testing.T) {
		rules := []AutoApproveRule{autoRule("g-cat", "global", "category", "Git"), autoRule("g-tool", "global", "tool", "create_pr"), autoRule("w-cat", "workspace", "category", "Git"), autoRule("s-cat", "session", "category", "Git")}
		for _, tc := range []struct {
			n  int
			id string
		}{{4, "s-cat"}, {3, "w-cat"}, {2, "g-tool"}} {
			if r := ResolveAutoApprove(rules[:tc.n], c); r == nil || r.ID != tc.id {
				t.Fatal(r)
			}
		}
		rules = append(rules, autoRule("s-tool-old", "session", "tool", "create_pr"), autoRule("s-tool-new", "session", "tool", "create_pr"))
		if r := ResolveAutoApprove(rules, c); r == nil || r.ID != "s-tool-old" {
			t.Fatal("oldest equal rule lost", r)
		}
	})
	t.Run("audit_reason_names_the_policy", func(t *testing.T) {
		r := autoRule("01ABC", "workspace", "category", "Git")
		reason := AutoApproveAuditReason(r)
		if !strings.HasPrefix(reason, "auto-approved by policy '01ABC'") || !strings.Contains(reason, "workspace ws1") || !strings.Contains(reason, "category 'Git'") {
			t.Fatal(reason)
		}
		r = autoRule("ack", "session", "tool", "merge_pr")
		r.AllowIrreversible = true
		if got := AutoApproveAuditReason(r); got != "auto-approved by policy 'ack' (session s1, tool otto.merge_pr, irreversible allowed) [rule ack]" {
			t.Fatal(got)
		}
	})
}
