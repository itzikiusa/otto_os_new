package mcp

import "strings"

// PolicyRule is the source policy-as-code artifact. Repositories select enabled
// global/workspace rules; Priority orders display, never authorization severity.
type PolicyRule struct {
	ID          string  `json:"id"`
	WorkspaceID *string `json:"workspace_id"`
	Name        string  `json:"name"`
	Enabled     bool    `json:"enabled"`
	Priority    int64   `json:"priority"`
	Match       any     `json:"match"`
	Effect      string  `json:"effect"`
	Reason      *string `json:"reason"`
	CreatedBy   string  `json:"created_by"`
	CreatedAt   string  `json:"created_at"`
	UpdatedAt   string  `json:"updated_at"`
}

type PolicyContext struct {
	ServerID, ServerName, Tool, RiskLabel, InjectionRisk string
	Mutating                                             bool
	Direction, CallerKind                                string
	WorkspaceID                                          *string
}

type PolicyEffect struct{ Kind, Reason string }

func injectionRank(level string) int {
	switch level {
	case "low":
		return 0
	case "high":
		return 2
	default:
		return 1
	}
}
func effectRank(effect string) int {
	switch effect {
	case "deny":
		return 3
	case "require_approval":
		return 2
	case "require_dry_run":
		return 1
	default:
		return 0
	}
}

// policyGlob deliberately supports only case-sensitive '*', as source does.
func policyGlob(pattern, text string) bool {
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == text
	}
	index := 0
	for i, part := range parts {
		if part == "" {
			continue
		}
		switch {
		case i == 0:
			if !strings.HasPrefix(text[index:], part) {
				return false
			}
			index += len(part)
		case i == len(parts)-1:
			if !strings.HasSuffix(text[index:], part) {
				return false
			}
		default:
			found := strings.Index(text[index:], part)
			if found < 0 {
				return false
			}
			index += found + len(part)
		}
	}
	return true
}

func ruleMatches(match any, c PolicyContext) bool {
	object := clientObject(match)
	exact := map[string]string{"server_id": c.ServerID, "server_name": c.ServerName, "tool": c.Tool, "risk_label": c.RiskLabel, "direction": c.Direction, "caller_kind": c.CallerKind}
	for key, actual := range exact {
		if value, ok := object[key].(string); ok && value != actual {
			return false
		}
	}
	if value, ok := object["tool_glob"].(string); ok && !policyGlob(value, c.Tool) {
		return false
	}
	if value, ok := object["min_injection_risk"].(string); ok && injectionRank(c.InjectionRisk) < injectionRank(value) {
		return false
	}
	if value, ok := object["mutating"].(bool); ok && value != c.Mutating {
		return false
	}
	if value, ok := object["workspace_id"].(string); ok && (c.WorkspaceID == nil || *c.WorkspaceID != value) {
		return false
	}
	return true
}

// EvaluatePolicy preserves most-restrictive-wins and the first equal-severity
// rule's reason. Source ignores unknown/mistyped match fields, and unknown
// effects have allow severity; this evaluator adds no stricter policy.
func EvaluatePolicy(rules []PolicyRule, c PolicyContext) PolicyEffect {
	best := -1
	rank := -1
	for i, r := range rules {
		if !r.Enabled || !ruleMatches(r.Match, c) {
			continue
		}
		if candidate := effectRank(r.Effect); candidate > rank {
			best = i
			rank = candidate
		}
	}
	if best < 0 {
		return PolicyEffect{Kind: "allow"}
	}
	r := rules[best]
	reason := "policy '" + r.Name + "'"
	if r.Reason != nil {
		reason = *r.Reason
	}
	switch r.Effect {
	case "deny", "require_approval", "require_dry_run":
		return PolicyEffect{Kind: r.Effect, Reason: reason}
	default:
		return PolicyEffect{Kind: "allow"}
	}
}
