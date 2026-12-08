package automation

import (
	"encoding/json"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"otto/internal/textutil"
	"strings"
)

func FindJSONObject(text string) (string, bool) { return textutil.FindJSONObject(text) }

// Each json fence is considered first, then balanced object spans. Existing
// textutil owns balanced scanning; orderedjson owns source Value acceptance and
// duplicate collapse. Typed role schemas are applied to that materialized Value.
func goalCandidates(text string, accept func(any) bool) bool {
	rest := text
	for {
		start := strings.Index(rest, "```json")
		if start < 0 {
			break
		}
		body := rest[start+len("```json"):]
		end := strings.Index(body, "```")
		if end < 0 {
			break
		}
		if v, e := orderedjson.Decode([]byte(strings.TrimSpace(body[:end]))); e == nil && accept(v) {
			return true
		}
		rest = body[end+3:]
	}
	rest = text
	for {
		span, ok := textutil.FindJSONObject(rest)
		if !ok {
			break
		}
		if v, e := orderedjson.Decode([]byte(span)); e == nil && accept(v) {
			return true
		}
		offset := strings.Index(rest, span)
		rest = rest[offset+len(span):]
	}
	return false
}
func parseGoalObject(text string, schema serdejson.Schema, out any, accept func(*orderedjson.Object) bool) bool {
	return goalCandidates(text, func(v any) bool {
		o, ok := v.(*orderedjson.Object)
		if !ok || !accept(o) {
			return false
		}
		fields, e := serdejson.ParseContentValue(v, schema)
		if e != nil {
			return false
		}
		raw, err := sourceJSON(fields)
		return err == nil && json.Unmarshal(raw, out) == nil
	})
}
func ParseDefinition(text string) *GoalLoopDefinition {
	var result GoalLoopDefinition
	if parseGoalObject(text, goalLoopDefinitionSchema(), &result, func(o *orderedjson.Object) bool {
		_, title := o.Get("title")
		_, criteria := o.Get("acceptance_criteria")
		return title || criteria
	}) {
		return &result
	}
	return nil
}
func ParseEvaluation(text string) *GoalLoopEvaluation {
	var result GoalLoopEvaluation
	if parseGoalObject(text, goalLoopEvaluationSchema(), &result, func(o *orderedjson.Object) bool {
		_, verdict := o.Get("verdict")
		_, progress := o.Get("progress_pct")
		return verdict && progress
	}) {
		return &result
	}
	return nil
}

type ExecutorResult struct {
	Summary      string   `json:"summary"`
	ChangedFiles []string `json:"changed_files"`
	Notes        string   `json:"notes"`
	Blockers     []string `json:"blockers"`
}

func goalExecutorResultSchema() serdejson.Schema {
	str := serdejson.Field{Kind: serdejson.String}
	return serdejson.Schema{Name: "ExecutorResult", Fields: []serdejson.Field{{Name: "summary", Kind: serdejson.String, Default: true}, {Name: "changed_files", Kind: serdejson.Array, Element: &str, Default: true}, {Name: "notes", Kind: serdejson.String, Default: true}, {Name: "blockers", Kind: serdejson.Array, Element: &str, Default: true}}}
}

func ParseExecutorResult(text string) *ExecutorResult {
	result := ExecutorResult{ChangedFiles: []string{}, Blockers: []string{}}
	schema := goalExecutorResultSchema()
	if parseGoalObject(text, schema, &result, func(o *orderedjson.Object) bool {
		for _, k := range []string{"summary", "changed_files", "notes", "blockers"} {
			if _, ok := o.Get(k); ok {
				return true
			}
		}
		return false
	}) {
		return &result
	}
	return nil
}
func ParseReview(text string) json.RawMessage {
	var result json.RawMessage
	goalCandidates(text, func(v any) bool {
		o, ok := v.(*orderedjson.Object)
		if !ok {
			return false
		}
		a, _ := o.Get("approved")
		f, _ := o.Get("findings")
		if _, ok := a.(bool); !ok {
			return false
		}
		if _, ok := f.([]any); !ok {
			return false
		}
		raw, e := orderedjson.Marshal(v)
		if e != nil {
			return false
		}
		result = raw
		return true
	})
	return result
}
