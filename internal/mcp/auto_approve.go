package mcp

import "fmt"

// AutoApproveRule is the source persisted/wire rule; resolution selects among
// already applicable rules without granting token, enable or resource access.
type AutoApproveRule struct {
	ID                string  `json:"id"`
	Name              string  `json:"name"`
	Enabled           bool    `json:"enabled"`
	Scope             string  `json:"scope"`
	WorkspaceID       *string `json:"workspace_id"`
	SessionID         *string `json:"session_id"`
	TargetKind        string  `json:"target_kind"`
	Target            string  `json:"target"`
	AllowIrreversible bool    `json:"allow_irreversible"`
	Note              *string `json:"note"`
	CreatedBy         string  `json:"created_by"`
	CreatedAt         string  `json:"created_at"`
	UpdatedAt         string  `json:"updated_at"`
}

type AutoApproveCall struct {
	Tool                   string
	Category               *string
	Irreversible           bool
	WorkspaceID, SessionID *string
}

func samePresent(a, b *string) bool { return a != nil && b != nil && *a == *b }

// AutoApproveCovers preserves unknown-scope/kind rejection and the source
// irreversible guardrail: a category never covers an irreversible call.
func AutoApproveCovers(rule AutoApproveRule, call AutoApproveCall) bool {
	if !rule.Enabled {
		return false
	}
	switch rule.Scope {
	case "global":
	case "workspace":
		if !samePresent(rule.WorkspaceID, call.WorkspaceID) {
			return false
		}
	case "session":
		if !samePresent(rule.SessionID, call.SessionID) {
			return false
		}
	default:
		return false
	}
	switch rule.TargetKind {
	case "tool":
		return rule.Target == call.Tool && (!call.Irreversible || rule.AllowIrreversible)
	case "category":
		return !call.Irreversible && call.Category != nil && *call.Category == rule.Target
	default:
		return false
	}
}
func autoApproveRank(rule AutoApproveRule) int {
	scope := 1
	switch rule.Scope {
	case "session":
		scope = 3
	case "workspace":
		scope = 2
	}
	rank := scope * 2
	if rule.TargetKind == "tool" {
		rank++
	}
	return rank
}

// ResolveAutoApprove returns the narrowest covering rule; ties retain the first
// input rule (the repository supplies oldest-first ordering).
func ResolveAutoApprove(rules []AutoApproveRule, call AutoApproveCall) *AutoApproveRule {
	best := -1
	for i := range rules {
		if AutoApproveCovers(rules[i], call) && (best < 0 || autoApproveRank(rules[i]) > autoApproveRank(rules[best])) {
			best = i
		}
	}
	if best < 0 {
		return nil
	}
	return &rules[best]
}
func AutoApproveScopeLabel(rule AutoApproveRule) string {
	id := func(value *string) string {
		if value == nil {
			return "?"
		}
		return *value
	}
	switch rule.Scope {
	case "workspace":
		return "workspace " + id(rule.WorkspaceID)
	case "session":
		return "session " + id(rule.SessionID)
	default:
		return rule.Scope
	}
}
func AutoApproveAuditReason(rule AutoApproveRule) string {
	target := "tool otto." + rule.Target
	if rule.TargetKind == "category" {
		target = "category '" + rule.Target + "'"
	}
	irreversible := ""
	if rule.AllowIrreversible {
		irreversible = ", irreversible allowed"
	}
	return fmt.Sprintf("auto-approved by policy '%s' (%s, %s%s) [rule %s]", rule.Name, AutoApproveScopeLabel(rule), target, irreversible, rule.ID)
}
