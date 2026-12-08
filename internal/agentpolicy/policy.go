// Package agentpolicy preserves the source personal-agent tool and direct-route
// policy. It shares the actual outward catalog classification; it adds no
// workspace filesystem fence or replacement authorization model.
package agentpolicy

import (
	"fmt"
	"otto/internal/mcp/outward"
	"otto/internal/mcp/valuejson"
	"otto/internal/orderedjson"
	"slices"
	"sort"
	"strings"
)

type GateKind string

const (
	Pass          GateKind = "pass"
	Deny          GateKind = "deny"
	ForceApproval GateKind = "force_approval"
)

type Gate struct {
	Kind         GateKind
	Reason, Risk string
}
type Enforcement struct {
	Kind  string   `json:"kind"`
	Terms []string `json:"terms"`
}
type Rule struct {
	ID      string       `json:"id"`
	Text    string       `json:"text"`
	Enforce *Enforcement `json:"enforce"`
}

func asciiLower(text string) string {
	raw := []byte(text)
	for i, b := range raw {
		if b >= 'A' && b <= 'Z' {
			raw[i] = b + 'a' - 'A'
		}
	}
	return string(raw)
}
func ReadOnlyDenies(bare string) bool {
	return outward.ToolIsMutating(bare) || slices.Contains(readOnlyExtraDeny, bare)
}
func keyIsSensitive(key string) bool {
	lower := asciiLower(key)
	if strings.Contains(lower, "page") || strings.Contains(lower, "next") || strings.Contains(lower, "cursor") {
		return false
	}
	return slices.Contains(sensitiveKeys, lower) || strings.HasSuffix(lower, "_password") || strings.HasSuffix(lower, "_secret") || strings.HasSuffix(lower, "_token") || strings.HasSuffix(lower, "_api_key")
}
func findSensitive(value any) *string {
	switch v := value.(type) {
	case *orderedjson.Object:
		var hit *string
		v.Range(func(key string, item any) bool {
			if keyIsSensitive(key) {
				text := "argument `" + key + "`"
				hit = &text
			} else {
				hit = findSensitive(item)
			}
			return hit == nil
		})
		return hit
	case map[string]any:
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			if keyIsSensitive(key) {
				hit := "argument `" + key + "`"
				return &hit
			}
			if hit := findSensitive(v[key]); hit != nil {
				return hit
			}
		}
	case []any:
		for _, item := range v {
			if hit := findSensitive(item); hit != nil {
				return hit
			}
		}
	case string:
		if strings.HasPrefix(v, "/") || strings.HasPrefix(v, "http") {
			lower := asciiLower(v)
			for _, marker := range sensitiveValueMarkers {
				if strings.Contains(lower, marker) {
					hit := "a value mentioning `" + strings.TrimLeft(marker, "/") + "`"
					return &hit
				}
			}
		}
	}
	return nil
}
func SensitiveReason(bare string, args any) *string {
	if !outward.ToolIsMutating(bare) {
		return nil
	}
	if slices.Contains(sensitiveTools, bare) {
		reason := "otto." + bare + " uses stored account credentials"
		return &reason
	}
	if slices.Contains(sharingDestinationTools, bare) {
		destination := policyObjectValue(args, "destination")
		kind, ok := policyObjectValue(destination, "type").(string)
		if !ok {
			kind = "none"
		}
		if kind != "none" {
			reason := fmt.Sprintf("otto.%s shares its reports to a %s destination", bare, kind)
			return &reason
		}
	}
	if hit := findSensitive(args); hit != nil {
		reason := fmt.Sprintf("otto.%s looks like an account / credential / sharing change (%s)", bare, *hit)
		return &reason
	}
	return nil
}
func containsWord(hay, needle string) bool {
	from := 0
	for {
		pos := strings.Index(hay[from:], needle)
		if pos < 0 {
			return false
		}
		at := from + pos
		if at == 0 || !asciiAlphanumeric(hay[at-1]) {
			return true
		}
		from = at + len(needle)
	}
}
func asciiAlphanumeric(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
}
func DeriveEnforcement(text string) *Enforcement {
	lower := " " + asciiLower(text) + " "
	kind := ""
	for _, phrase := range approvalPhrases {
		if strings.Contains(lower, phrase) {
			kind = "approval"
			break
		}
	}
	if kind == "" {
		for _, phrase := range denyPhrases {
			if strings.Contains(lower, " "+phrase) {
				kind = "deny"
				break
			}
		}
	}
	if kind == "" {
		return nil
	}
	terms := []string{}
	push := func(term string) {
		term = asciiLower(strings.TrimSpace(term))
		if len(term) >= 2 && !slices.Contains(terms, term) {
			terms = append(terms, term)
		}
	}
	for _, quote := range []string{"\"", "'", "`"} {
		parts := strings.Split(text, quote)
		if len(parts) >= 3 && len(parts)%2 == 1 {
			for i := 1; i < len(parts); i += 2 {
				if len(parts[i]) <= 64 {
					push(parts[i])
				}
			}
		}
	}
	for _, word := range strings.Fields(text) {
		if strings.HasPrefix(word, "#") {
			channel := word[1:]
			end := 0
			for end < len(channel) && (asciiAlphanumeric(channel[end]) || channel[end] == '-' || channel[end] == '_') {
				end++
			}
			if end > 0 {
				push("#" + channel[:end])
			}
		}
	}
	for _, target := range targetVocab {
		if containsWord(lower, target[0]) {
			push(target[1])
		}
	}
	if len(terms) == 0 {
		return nil
	}
	return &Enforcement{Kind: kind, Terms: terms}
}

type RuleMatch struct{ Kind, Text, Term string }

func RuleVerdict(rules []Rule, bare string, args any) *RuleMatch {
	if !outward.ToolIsMutating(bare) {
		return nil
	}
	raw, err := valuejson.Marshal(args)
	if err != nil {
		return nil
	}
	hay := asciiLower(bare + " " + string(raw))
	var approval *RuleMatch
	for _, rule := range rules {
		if rule.Enforce == nil {
			continue
		}
		for _, term := range rule.Enforce.Terms {
			if !containsWord(hay, term) {
				continue
			}
			switch rule.Enforce.Kind {
			case "deny":
				return &RuleMatch{Kind: "deny", Text: rule.Text, Term: term}
			case "approval":
				if approval == nil {
					approval = &RuleMatch{Kind: "approval", Text: rule.Text, Term: term}
				}
			}
			break
		}
	}
	return approval
}
func Decide(readOnly bool, rules []Rule, bare string, args any) Gate {
	if readOnly && ReadOnlyDenies(bare) {
		return Gate{Kind: Deny, Reason: fmt.Sprintf("this agent session is read-only (proactive or a read-only schedule): otto.%s is not allowed — record what you would do as a finding in your report instead", bare)}
	}
	rule := RuleVerdict(rules, bare, args)
	if rule != nil && rule.Kind == "deny" {
		return Gate{Kind: Deny, Reason: fmt.Sprintf("blocked by the agent's rule \"%s\" (the call mentions `%s`)", rule.Text, rule.Term)}
	}
	if reason := SensitiveReason(bare, args); reason != nil {
		return Gate{Kind: ForceApproval, Reason: "sensitive action — always needs your approval: " + *reason, Risk: "sensitive"}
	}
	if rule != nil {
		return Gate{Kind: ForceApproval, Reason: fmt.Sprintf("the agent's rule \"%s\" asks first (the call mentions `%s`)", rule.Text, rule.Term), Risk: "agent_rule"}
	}
	return Gate{Kind: Pass}
}
func MetaIsReadOnly(meta any) bool {
	object, _ := meta.(map[string]any)
	return object["read_only"] == true
}
func UnattendedAutomation(meta any) bool {
	object, _ := meta.(map[string]any)
	source, _ := object["source"].(string)
	return source == "scheduled_task" || source == "workflow"
}
func templateMatches(pattern, template string) bool {
	p, t := strings.Split(pattern, "/"), strings.Split(template, "/")
	if len(p) != len(t) {
		return false
	}
	for i, part := range p {
		if part == "{}" {
			if !strings.HasPrefix(t[i], "{") || !strings.HasSuffix(t[i], "}") {
				return false
			}
		} else if part != t[i] {
			return false
		}
	}
	return true
}
func ReadOnlyRouteAllowed(method, template string) bool {
	if method == "GET" || method == "HEAD" || method == "OPTIONS" {
		return true
	}
	template = strings.TrimPrefix(template, "/api/v1")
	for _, pattern := range readOnlyPostAllow {
		if templateMatches(pattern, template) {
			return true
		}
	}
	return false
}

func policyObjectValue(value any, key string) any {
	if o, ok := value.(*orderedjson.Object); ok {
		v, _ := o.Get(key)
		return v
	}
	m, _ := value.(map[string]any)
	return m[key]
}
