package designhall

import (
	"fmt"
	"otto/internal/orderedjson"
	"sort"
	"strings"
	"unicode"
)

const MinDesignSignals = 3
const MinDesignArtifacts = 2
const MaxDesignEvidence = 20
const MaxDesignCandidates = 50

type RuleCandidate struct {
	Key           string   `json:"key"`
	Kind          string   `json:"kind"`
	Rule          string   `json:"rule"`
	Rationale     string   `json:"rationale"`
	SignalIDs     []string `json:"signal_ids"`
	SignalCount   uint64   `json:"signal_count"`
	ArtifactCount uint64   `json:"artifact_count"`
	Ready         bool     `json:"ready"`
}

func DesignLearnSlug(text string) string {
	var out strings.Builder
	last := rune(0)
	for _, c := range strings.ToLower(strings.TrimSpace(text)) {
		if out.Len() >= 48 {
			break
		}
		switch {
		case c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_':
			out.WriteRune(c)
			last = c
		case (unicode.IsSpace(c) || c == '.') && last != '_' && out.Len() > 0:
			out.WriteByte('_')
			last = '_'
		}
	}
	return strings.TrimRight(out.String(), "_")
}
func DesignLearnProperty(path string) *string {
	p := strings.TrimLeft(strings.TrimSpace(path), "+-")
	if p == "" || p == "$" {
		return nil
	}
	var norm strings.Builder
	depth := 0
	for _, c := range p {
		switch {
		case c == '[':
			depth++
			if depth == 1 {
				norm.WriteString("[]")
			}
		case c == ']':
			if depth > 0 {
				depth--
			}
		case depth == 0:
			norm.WriteRune(c)
		}
	}
	parts := []string{}
	for _, part := range strings.Split(norm.String(), ".") {
		if part != "" {
			parts = append(parts, part)
		}
	}
	if len(parts) > 2 {
		parts = parts[len(parts)-2:]
	}
	out := takeChars(strings.Join(parts, "."), 80)
	if out == "" || out == "[]" {
		return nil
	}
	return ptr(out)
}

type designRuleGroup struct {
	kind, label, extra string
	signals            []string
	artifacts          map[string]bool
	against            int
}

func (g *designRuleGroup) add(s DesignSignal) {
	if inStrings(s.ID, g.signals) {
		return
	}
	g.signals = append(g.signals, s.ID)
	g.artifacts[s.ArtifactID] = true
}
func designPayloadString(value any, key string) string {
	text, _ := get(value, key).(string)
	return strings.TrimSpace(text)
}

// ExtractDesignRules is deterministic aggregation only. It never calls a model or writes a rule.
func ExtractDesignRules(signals []DesignSignal) []RuleCandidate {
	sorted := append([]DesignSignal{}, signals...)
	sort.SliceStable(sorted, func(i, j int) bool {
		cmp := sorted[i].CreatedAt.Compare(sorted[j].CreatedAt)
		if cmp != 0 {
			return cmp > 0
		}
		return sorted[i].ID < sorted[j].ID
	})
	groups := map[string]*designRuleGroup{}
	rejected := map[string]int{}
	group := func(key, kind string) *designRuleGroup {
		g := groups[key]
		if g == nil {
			g = &designRuleGroup{kind: kind, signals: []string{}, artifacts: map[string]bool{}}
			groups[key] = g
		}
		return g
	}
	for _, s := range sorted {
		v, _ := orderedjson.Decode(s.Payload)
		switch s.Kind {
		case "variant_accepted", "variant_chosen":
			if direction := designPayloadString(v, "direction"); direction != "" {
				key := DesignLearnSlug(direction)
				if key == "" {
					continue
				}
				g := group("variant_direction:"+key, "variant_preference")
				if g.label == "" {
					g.label = takeChars(direction, 48)
				}
				g.add(s)
			}
		case "variant_rejected":
			if direction := designPayloadString(v, "direction"); direction != "" {
				if key := DesignLearnSlug(direction); key != "" {
					rejected[key]++
				}
			}
			if reason := designPayloadString(v, "reason"); reason != "" {
				key := DesignLearnSlug(reason)
				if key == "" || key == "other" {
					continue
				}
				g := group("reject_reason:"+key, "reject_reason")
				if g.label == "" {
					g.label = strings.ReplaceAll(key, "_", " ")
				}
				g.add(s)
			}
		case "edit_after_draft":
			format := designPayloadString(v, "format")
			if format == "" {
				format = "design"
			}
			format = DesignLearnSlug(format)
			paths, ok := get(get(v, "summary"), "changed_paths").([]any)
			if !ok {
				continue
			}
			props := map[string]bool{}
			for _, value := range paths {
				if text, ok := value.(string); ok {
					if p := DesignLearnProperty(text); p != nil {
						props[*p] = true
					}
				}
			}
			for p := range props {
				g := group("edit_property:"+format+":"+p, "edit_after_draft")
				if g.label == "" {
					g.label = p
					g.extra = format
				}
				g.add(s)
			}
		case "a11y_fix":
			disposition := designPayloadString(v, "disposition")
			if disposition == "" {
				disposition = "accepted"
			}
			if disposition != "accepted" && disposition != "fixed" && disposition != "applied" {
				continue
			}
			rule := designPayloadString(v, "rule")
			if rule == "" {
				continue
			}
			key := DesignLearnSlug(rule)
			if key == "" {
				continue
			}
			g := group("a11y:"+key, "a11y")
			if g.label == "" {
				g.label = takeChars(rule, 80)
			}
			g.add(s)
		}
	}
	out := []RuleCandidate{}
	for key, g := range groups {
		if g.kind == "variant_preference" {
			g.against = rejected[strings.TrimPrefix(key, "variant_direction:")]
		}
		n, m := len(g.signals), len(g.artifacts)
		rule, rationale := designRulePhrase(g, n, m)
		ready := n >= MinDesignSignals && m >= MinDesignArtifacts
		if g.kind == "variant_preference" {
			ready = ready && n > g.against
		}
		evidence := append([]string{}, g.signals[:min(len(g.signals), MaxDesignEvidence)]...)
		out = append(out, RuleCandidate{Key: key, Kind: g.kind, Rule: rule, Rationale: rationale, SignalIDs: evidence, SignalCount: uint64(n), ArtifactCount: uint64(m), Ready: ready})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Ready != out[j].Ready {
			return out[i].Ready
		}
		if out[i].SignalCount != out[j].SignalCount {
			return out[i].SignalCount > out[j].SignalCount
		}
		return out[i].Key < out[j].Key
	})
	return out[:min(len(out), MaxDesignCandidates)]
}
func designRulePhrase(g *designRuleGroup, n, m int) (string, string) {
	arts := "artifacts"
	if m == 1 {
		arts = "artifact"
	}
	switch g.kind {
	case "variant_preference":
		return fmt.Sprintf("When offering design directions, lead with the \"%s\" direction — the team picks it most.", g.label), fmt.Sprintf("Chosen %d× across %d %s (rejected %d× when offered).", n, m, arts, g.against)
	case "reject_reason":
		return fmt.Sprintf("Avoid drafts that read as \"%s\" — the team rejects variants for it.", g.label), fmt.Sprintf("Variants rejected as \"%s\" %d× across %d %s.", g.label, n, m, arts)
	case "edit_after_draft":
		return fmt.Sprintf("In %s drafts, get `%s` right the first time (match the team's usual choice) — humans keep changing it after the agent's draft.", g.extra, g.label), fmt.Sprintf("`%s` edited right after an agent draft %d× across %d %s %s.", g.label, n, m, g.extra, arts)
	default:
		return fmt.Sprintf("Before finishing a design, check the \"%s\" accessibility rule — the team keeps accepting that fix.", g.label), fmt.Sprintf("Accessibility fix \"%s\" accepted %d× across %d %s.", g.label, n, m, arts)
	}
}
