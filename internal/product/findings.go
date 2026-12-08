package product

import (
	"encoding/json"
	"otto/internal/serdejson"
	"otto/internal/textutil"
)

type FoundQuestion struct {
	Text      string `json:"text"`
	Rationale string `json:"rationale"`
	Category  string `json:"category"`
}
type FoundLearning struct {
	Kind  string `json:"kind"`
	Title string `json:"title"`
	Body  string `json:"body"`
}
type Findings struct {
	Summary            string          `json:"summary"`
	RelatedRepos       []string        `json:"related_repos"`
	Functionalities    []string        `json:"functionalities"`
	IntegrationPoints  []string        `json:"integration_points"`
	Risks              []string        `json:"risks"`
	OpenQuestions      []FoundQuestion `json:"open_questions"`
	SuggestedLearnings []FoundLearning `json:"suggested_learnings"`
}
type SummaryFindings struct {
	Summary            string          `json:"summary"`
	Questions          []FoundQuestion `json:"questions"`
	RelatedRepos       []string        `json:"related_repos"`
	Functionalities    []string        `json:"functionalities"`
	IntegrationPoints  []string        `json:"integration_points"`
	Risks              []string        `json:"risks"`
	SuggestedLearnings []FoundLearning `json:"suggested_learnings"`
	ConflictNotes      string          `json:"conflict_notes"`
}
type RewriteFindings struct {
	Title        string `json:"title"`
	BodyMarkdown string `json:"body_markdown"`
	ChangeNotes  string `json:"change_notes"`
}
type PlanFindings struct {
	PlanMarkdown string `json:"plan_markdown"`
}

func stringField(name string, defaults bool) serdejson.Field {
	return serdejson.Field{Name: name, Kind: serdejson.String, Required: !defaults, Default: defaults}
}
func stringsField(name string, defaults bool) serdejson.Field {
	return serdejson.Field{Name: name, Kind: serdejson.Array, Required: !defaults, Default: defaults, Element: &serdejson.Field{Kind: serdejson.String}}
}
func structsField(name string, schema *serdejson.Schema, defaults bool) serdejson.Field {
	return serdejson.Field{Name: name, Kind: serdejson.Array, Required: !defaults, Default: defaults, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: schema}}
}

var questionSchema = serdejson.Schema{Name: "FoundQuestion", Fields: []serdejson.Field{stringField("text", false), stringField("rationale", true), stringField("category", true)}}
var learningSchema = serdejson.Schema{Name: "FoundLearning", Fields: []serdejson.Field{stringField("kind", false), stringField("title", false), stringField("body", false)}}
var findingsSchema = serdejson.Schema{Name: "Findings", Fields: []serdejson.Field{stringField("summary", false), stringsField("related_repos", false), stringsField("functionalities", false), stringsField("integration_points", false), stringsField("risks", false), structsField("open_questions", &questionSchema, false), structsField("suggested_learnings", &learningSchema, false)}}
var summarySchema = serdejson.Schema{Name: "SummaryFindings", Fields: []serdejson.Field{stringField("summary", true), structsField("questions", &questionSchema, true), stringsField("related_repos", true), stringsField("functionalities", true), stringsField("integration_points", true), stringsField("risks", true), structsField("suggested_learnings", &learningSchema, true), stringField("conflict_notes", true)}}
var rewriteSchema = serdejson.Schema{Name: "RewriteFindings", Fields: []serdejson.Field{stringField("title", false), stringField("body_markdown", false), stringField("change_notes", false)}}
var planSchema = serdejson.Schema{Name: "PlanFindings", Fields: []serdejson.Field{stringField("plan_markdown", false)}}

func ExtractJSONBlock(raw string) (any, bool) { return textutil.ExtractJSON(raw) }

// decodeFindingsValue follows source from_value rather than directly decoding
// reply bytes: Value has already enforced strict numbers/Unicode and collapsed
// duplicate map keys before the typed Serde visitor runs.
func decodeFindingsValue[T any](value any, schema serdejson.Schema) (T, bool) {
	var out T
	raw, e := json.Marshal(value)
	if e != nil {
		return out, false
	}
	canonical, e := materializeFindingsStruct(raw, schema)
	if e != nil {
		return out, false
	}
	if json.Unmarshal(canonical, &out) != nil {
		return out, false
	}
	return out, true
}
func extractFindingsAs[T any](raw string, schema serdejson.Schema) (T, bool) {
	var out T
	_, ok := textutil.ExtractJSONWhere(raw, func(v any) bool {
		candidate, valid := decodeFindingsValue[T](v, schema)
		if valid {
			out = candidate
		}
		return valid
	})
	return out, ok
}
func extractFindings(raw string) (Findings, bool) {
	return extractFindingsAs[Findings](raw, findingsSchema)
}
func extractRewriteFindings(raw string) (RewriteFindings, bool) {
	return extractFindingsAs[RewriteFindings](raw, rewriteSchema)
}
func extractPlanFindings(raw string) (PlanFindings, bool) {
	return extractFindingsAs[PlanFindings](raw, planSchema)
}
func decodePlanFindingsValue(v any) (PlanFindings, bool) {
	return decodeFindingsValue[PlanFindings](v, planSchema)
}
func parseSummaryFindings(raw string) (SummaryFindings, bool) {
	v, ok := textutil.ExtractJSONWhere(raw, func(v any) bool {
		m, ok := v.(map[string]any)
		if !ok {
			return false
		}
		_, summary := m["summary"]
		_, questions := m["questions"]
		return summary || questions
	})
	if !ok {
		return SummaryFindings{}, false
	}
	return decodeFindingsValue[SummaryFindings](v, summarySchema)
}

// Materialization uses the shared schema parser for map/sequence acceptance;
// it adds source defaults and converts already-validated positional structs to
// named Go fields. It is not a second JSON validator/parser.
func materializeFindingsStruct(raw []byte, schema serdejson.Schema) (json.RawMessage, error) {
	fields, failure := serdejson.Parse(raw, schema)
	if failure != nil {
		return nil, failure
	}
	for _, field := range schema.Fields {
		value, exists := fields[field.Name]
		if !exists {
			if field.Default {
				switch field.Kind {
				case serdejson.String:
					fields[field.Name] = json.RawMessage(`""`)
				case serdejson.Array:
					fields[field.Name] = json.RawMessage(`[]`)
				}
			}
			continue
		}
		normalized, e := materializeFindingsField(value, field)
		if e != nil {
			return nil, e
		}
		fields[field.Name] = normalized
	}
	return json.Marshal(fields)
}
func materializeFindingsField(raw json.RawMessage, field serdejson.Field) (json.RawMessage, error) {
	if field.Kind == serdejson.Struct {
		return materializeFindingsStruct(raw, *field.Schema)
	}
	if field.Kind == serdejson.Array && field.Element != nil && field.Element.Kind == serdejson.Struct {
		var items []json.RawMessage
		if e := json.Unmarshal(raw, &items); e != nil {
			return nil, e
		}
		for i, item := range items {
			normalized, e := materializeFindingsField(item, *field.Element)
			if e != nil {
				return nil, e
			}
			items[i] = normalized
		}
		return json.Marshal(items)
	}
	return raw, nil
}
