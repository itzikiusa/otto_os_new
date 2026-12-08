// Package swarm contains the source Agent Swarm domain and its pure planning
// contracts. Runtime/session dependencies live in the separate runtime package.
package swarm

import (
	"embed"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"otto/internal/textutil"
)

const RecruiterSkillCap = 40

type PresetAgent struct {
	Key            string  `json:"key"`
	Name           string  `json:"name"`
	Title          string  `json:"title"`
	ReportsTo      *string `json:"reports_to"`
	Provider       string  `json:"provider"`
	Specialization string  `json:"specialization"`
}
type RecruitedSkill struct {
	Name    string `json:"name"`
	MustUse bool   `json:"must_use"`
	Why     string `json:"why"`
}
type RecruitedAgent struct {
	Name              string           `json:"name"`
	Title             string           `json:"title"`
	ReportsToTitle    *string          `json:"reports_to_title"`
	Specialization    string           `json:"specialization"`
	SoulMD            string           `json:"soul_md"`
	ScopeMD           string           `json:"scope_md"`
	Skills            []RecruitedSkill `json:"skills"`
	SuggestedProvider string           `json:"suggested_provider"`
	SuggestedModel    *string          `json:"suggested_model"`
	SuggestedSchedule *json.RawMessage `json:"suggested_schedule"`
	Avatar            string           `json:"avatar"`
}

var RecruitedSkillSchema = serdejson.Schema{Name: "RecruitedSkill", Fields: []serdejson.Field{{Name: "name", Kind: serdejson.String, Required: true}, {Name: "must_use", Kind: serdejson.Bool, Default: true}, {Name: "why", Kind: serdejson.String, Default: true}}}

// UnmarshalJSON preserves the nested derived struct's sequence visitor as
// well as its map form. The enclosing recruiter first captures a strict Value.
func (s *RecruitedSkill) UnmarshalJSON(raw []byte) error {
	fields, failure := serdejson.Parse(raw, RecruitedSkillSchema)
	if failure != nil {
		return failure
	}
	encoded, e := json.Marshal(fields)
	if e != nil {
		return e
	}
	type plain RecruitedSkill
	var out plain
	if e = json.Unmarshal(encoded, &out); e != nil {
		return e
	}
	*s = RecruitedSkill(out)
	return nil
}

var RecruitedAgentSchema = serdejson.Schema{Name: "RecruitedAgent", Fields: []serdejson.Field{
	{Name: "name", Kind: serdejson.String, Required: true}, {Name: "title", Kind: serdejson.String, Required: true}, {Name: "reports_to_title", Kind: serdejson.String, Nullable: true, Default: true},
	{Name: "specialization", Kind: serdejson.String, Required: true}, {Name: "soul_md", Kind: serdejson.String, Required: true}, {Name: "scope_md", Kind: serdejson.String, Required: true},
	{Name: "skills", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &RecruitedSkillSchema}},
	{Name: "suggested_provider", Kind: serdejson.String, Required: true}, {Name: "suggested_model", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "suggested_schedule", Kind: serdejson.Value, Nullable: true, Default: true}, {Name: "avatar", Kind: serdejson.String, Default: true},
}}

func CapSkillsForRole(all []string, role string, cap uint64) []string {
	lower := cases.Lower(language.Und)
	words := map[string]struct{}{}
	for _, word := range strings.Fields(lower.String(role)) {
		words[word] = struct{}{}
	}
	type scored struct {
		name  string
		score int
	}
	items := make([]scored, 0, len(all))
	for _, name := range all {
		score := 0
		n := lower.String(name)
		for word := range words {
			if strings.Contains(n, word) {
				score++
			}
		}
		items = append(items, scored{name, score})
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].score != items[j].score {
			return items[i].score > items[j].score
		}
		return items[i].name < items[j].name
	})
	count := len(items)
	if cap < uint64(count) {
		count = int(cap)
	}
	out := make([]string, 0, count)
	for _, item := range items[:count] {
		out = append(out, item.name)
	}
	return out
}
func IsPlan(raw json.RawMessage) bool {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		return false
	}
	value := obj["tasks"]
	return len(value) > 0 && value[0] == '['
}
func ExtractPlan(text string) json.RawMessage {
	var result json.RawMessage
	_, _ = textutil.ExtractJSONRawWhere(text, func(candidate string) bool {
		value, e := orderedjson.Decode([]byte(candidate))
		var raw json.RawMessage
		if e == nil {
			raw, e = orderedjson.Marshal(value)
		}
		if e == nil && IsPlan(raw) {
			result = raw
			return true
		}
		return false
	})
	return result
}
func PlanOK(text string) bool { return ExtractPlan(text) != nil }
func ParseRecruited(text string) *RecruitedAgent {
	var first json.RawMessage
	_, ok := textutil.ExtractJSONRawWhere(text, func(candidate string) bool {
		value, e := orderedjson.Decode([]byte(candidate))
		var raw json.RawMessage
		if e == nil {
			raw, e = orderedjson.Marshal(value)
		}
		if e != nil {
			return false
		}
		first = raw
		return true
	})
	if !ok {
		return nil
	}
	// from_value happens only after a strict full Value parse: duplicates already
	// collapsed, and invalid unknown Unicode/numbers cannot hide in IgnoredAny.
	fields, e := serdejson.ParseContent(first, RecruitedAgentSchema)
	if e != nil {
		return nil
	}
	raw, encodeErr := json.Marshal(fields)
	if encodeErr != nil {
		return nil
	}
	var agent RecruitedAgent
	if json.Unmarshal(raw, &agent) != nil {
		return nil
	}
	return &agent
}

//go:embed assets/prompts/*.txt
var promptFiles embed.FS

func prompt(name string) string {
	raw, e := promptFiles.ReadFile("assets/prompts/" + name + ".txt")
	if e != nil {
		panic(e)
	}
	return string(raw)
}

// renderSourceFormat performs the source format! substitutions once. User text
// inserted as a value is never interpreted as another template instruction.
func renderSourceFormat(format string, values map[string]string) string {
	var b strings.Builder
	for i := 0; i < len(format); {
		switch format[i] {
		case '{':
			if i+1 < len(format) && format[i+1] == '{' {
				b.WriteByte('{')
				i += 2
				continue
			}
			end := strings.IndexByte(format[i+1:], '}')
			if end < 0 {
				panic("invalid embedded Swarm format")
			}
			end += i + 1
			key := format[i+1 : end]
			value, ok := values[key]
			if !ok {
				panic("unknown embedded Swarm format key: " + key)
			}
			b.WriteString(value)
			i = end + 1
		case '}':
			if i+1 >= len(format) || format[i+1] != '}' {
				panic("invalid embedded Swarm format brace")
			}
			b.WriteByte('}')
			i += 2
		default:
			b.WriteByte(format[i])
			i++
		}
	}
	return b.String()
}
func RecruiterPrompt(role, name, mission string, titles, skills, providers []string, extra, theme *string) string {
	org := strings.Join(titles, ", ")
	if len(titles) == 0 {
		org = "(none yet)"
	}
	skillNames := strings.Join(skills, ", ")
	if len(skills) == 0 {
		skillNames = "(no library skills installed)"
	}
	ctx := ""
	if extra != nil {
		ctx = *extra
	}
	nameLine := ""
	if theme != nil && strings.TrimSpace(*theme) != "" {
		nameLine = "\nNAMING THEME: Give the agent a real, recognizable first name (or single memorable moniker) drawn from \"" + strings.TrimSpace(*theme) + "\". It MUST fit that theme and MUST NOT duplicate an existing teammate's name. Keep \"title\" as the role, not the theme.\n"
	}
	return renderSourceFormat(prompt("recruiter_prompt"), map[string]string{"role": role, "swarm_name": name, "swarm_mission": mission, "org": org, "skills": skillNames, "providers": strings.Join(providers, ", "), "ctx": ctx, "name_line": nameLine})
}
func PlannerAngles() []string {
	return []string{"Break the goal into the smallest shippable increments, end to end.", "Organize the work by component/area and call out cross-cutting concerns, risks, and testing."}
}
func rolesOf(agents []PresetAgent) string {
	out := make([]string, 0, len(agents))
	for _, a := range agents {
		out = append(out, fmt.Sprintf("- %s (%s)", a.Title, a.Name))
	}
	return strings.Join(out, "\n")
}
func PlannerPrompt(name, goal string, agents []PresetAgent, angle string) string {
	line := ""
	if strings.TrimSpace(angle) != "" {
		line = "\nPlanning emphasis for this pass: " + angle + "\n"
	}
	return renderSourceFormat(prompt("planner_prompt"), map[string]string{"project_name": name, "goal_md": goal, "roles": rolesOf(agents), "angle_line": line, "PLAN_SCHEMA": prompt("plan_schema")})
}
func DiscoveryPlannerPrompt(name, brief string, agents []PresetAgent, extra string) string {
	roles := rolesOf(agents)
	if len(agents) == 0 {
		roles = "(no preset agents — tasks will be picked up by whichever agents the swarm has)"
	}
	line := ""
	if strings.TrimSpace(extra) != "" {
		line = "\nExtra emphasis for this discovery: " + extra + "\n"
	}
	return renderSourceFormat(prompt("discovery_planner_prompt"), map[string]string{"project_name": name, "brief": brief, "roles_block": roles, "extra_line": line, "DISCOVERY_SCHEMA": prompt("discovery_schema")})
}
func PlannerSummarizerPrompt(name, goal string, agents []PresetAgent, candidates []string) string {
	var blocks strings.Builder
	for i, c := range candidates {
		fmt.Fprintf(&blocks, "\n--- Candidate plan %d ---\n%s\n", i+1, strings.TrimSpace(c))
	}
	return renderSourceFormat(prompt("planner_summarizer_prompt"), map[string]string{"project_name": name, "goal_md": goal, "roles": rolesOf(agents), "n": strconv.Itoa(len(candidates)), "blocks": blocks.String(), "PLAN_SCHEMA": prompt("plan_schema")})
}
