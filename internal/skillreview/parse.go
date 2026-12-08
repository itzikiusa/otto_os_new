package skillreview

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"otto/internal/core"
	"otto/internal/serdejson"
	"otto/internal/sessions/names"
	"otto/internal/skillmodel"
	"otto/internal/transcript"
	"sort"
	"strings"
	"unicode/utf8"
)

func normSeverity(s string) string {
	switch names.Lower(strings.TrimSpace(s)) {
	case "critical":
		return "Critical"
	case "high":
		return "High"
	case "low":
		return "Low"
	}
	return "Medium"
}

// This is only the source's balanced-substring selection; validation and typed
// Serde traversal remain in the shared parser, including unknown-field behavior.
func sliceJSON(text string, open, close rune) (string, bool) {
	start := strings.IndexRune(text, open)
	if start < 0 {
		return "", false
	}
	depth := 0
	inString, escaped := false, false
	for i, c := range text[start:] {
		if inString {
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		switch {
		case c == '"':
			inString = true
		case c == open:
			depth++
		case c == close:
			depth--
			if depth == 0 {
				return text[start : start+i+utf8.RuneLen(c)], true
			}
		}
	}
	return "", false
}

var rawFindingSchema = serdejson.Schema{Name: "RawFinding", Fields: []serdejson.Field{{Name: "severity", Kind: serdejson.String, Default: true}, {Name: "code", Kind: serdejson.String, Default: true}, {Name: "title", Kind: serdejson.String, Default: true}, {Name: "evidence", Kind: serdejson.String, Default: true}, {Name: "why", Kind: serdejson.String, Default: true}, {Name: "fix", Kind: serdejson.String, Default: true}}}
var rawScoreSchema = serdejson.Schema{Name: "RawScore", Fields: []serdejson.Field{{Name: "area", Kind: serdejson.String, Default: true}, {Name: "score", Kind: serdejson.Float64, Default: true}, {Name: "notes", Kind: serdejson.String, Default: true}}}

func textField(fields map[string]json.RawMessage, name string) string {
	var s string
	_ = json.Unmarshal(fields[name], &s)
	return s
}
func rawF32(raw json.RawMessage) float32 {
	if len(raw) == 0 {
		return 0
	}
	f, _ := serdejson.ParseFloat32Number(raw)
	return f
}
func rawFindings(raw []byte) ([]skillmodel.SkillFinding, bool) {
	_, e := serdejson.ParseField(raw, serdejson.Field{Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &rawFindingSchema}})
	if e != nil {
		return nil, false
	}
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) != nil {
		return nil, false
	}
	out := make([]skillmodel.SkillFinding, 0, len(items))
	for _, item := range items {
		f, e := serdejson.Parse(item, rawFindingSchema)
		if e != nil {
			return nil, false
		}
		out = append(out, skillmodel.SkillFinding{Severity: normSeverity(textField(f, "severity")), Code: textField(f, "code"), Title: textField(f, "title"), Evidence: textField(f, "evidence"), Why: textField(f, "why"), Fix: textField(f, "fix")})
	}
	return out, true
}
func parseSkillFindings(text string) ([]skillmodel.SkillFinding, bool) {
	s, ok := sliceJSON(text, '[', ']')
	if !ok {
		return nil, false
	}
	out, ok := rawFindings([]byte(s))
	if !ok {
		return nil, false
	}
	for _, f := range out {
		if strings.TrimSpace(f.Title) == "" || strings.TrimSpace(f.Evidence) == "" {
			return nil, false
		}
	}
	return out, true
}
func readSkillFindings(path string) ([]skillmodel.SkillFinding, bool) {
	b, e := os.ReadFile(path)
	if e != nil || !utf8.Valid(b) {
		return nil, false
	}
	v, ok := parseSkillFindings(string(b))
	if ok {
		_ = os.Remove(path)
	}
	return v, ok
}
func parseFixNote(text string) (string, bool) {
	s, ok := sliceJSON(text, '{', '}')
	if !ok {
		return "", false
	}
	schema := serdejson.Schema{Name: "RawFix", Fields: []serdejson.Field{{Name: "applied", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.String}}, {Name: "skipped", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.String}}, {Name: "notes", Kind: serdejson.String, Default: true}}}
	fields, e := serdejson.Parse([]byte(s), schema)
	if e != nil {
		return "", false
	}
	var applied, skipped []string
	_ = json.Unmarshal(fields["applied"], &applied)
	_ = json.Unmarshal(fields["skipped"], &skipped)
	note := fmt.Sprintf("%d fix(es) applied", len(applied))
	if len(skipped) > 0 {
		note += fmt.Sprintf(", %d skipped", len(skipped))
	}
	if n := strings.TrimSpace(textField(fields, "notes")); n != "" {
		note += " — " + n
	}
	return note, true
}
func readFixNote(path string) (string, bool) {
	b, e := os.ReadFile(path)
	if e != nil || !utf8.Valid(b) {
		return "", false
	}
	v, ok := parseFixNote(string(b))
	if ok {
		_ = os.Remove(path)
	}
	return v, ok
}
func parseSummary(text string) (skillmodel.SkillReviewSummary, bool) {
	s, ok := sliceJSON(text, '{', '}')
	if !ok {
		return skillmodel.SkillReviewSummary{}, false
	}
	schema := serdejson.Schema{Name: "RawSummary", Fields: []serdejson.Field{{Name: "verdict", Kind: serdejson.String, Default: true}, {Name: "average_score", Kind: serdejson.Float64, Default: true}, {Name: "scorecard", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &rawScoreSchema}}, {Name: "findings", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &rawFindingSchema}}, {Name: "patch_plan", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.String}}}}
	fields, e := serdejson.Parse([]byte(s), schema)
	if e != nil {
		return skillmodel.SkillReviewSummary{}, false
	}
	v := skillmodel.SkillReviewSummary{Verdict: textField(fields, "verdict"), AverageScore: rawF32(fields["average_score"]), Scorecard: []skillmodel.SkillScoreRow{}, Findings: []skillmodel.SkillFinding{}, PatchPlan: []string{}}
	var cards []json.RawMessage
	_ = json.Unmarshal(fields["scorecard"], &cards)
	for _, card := range cards {
		f, e := serdejson.Parse(card, rawScoreSchema)
		if e != nil {
			return v, false
		}
		score := math.Round(float64(rawF32(f["score"])))
		score = math.Max(0, math.Min(5, score))
		v.Scorecard = append(v.Scorecard, skillmodel.SkillScoreRow{Area: textField(f, "area"), Score: uint8(score), Notes: textField(f, "notes")})
	}
	if raw := fields["findings"]; raw != nil {
		all, ok := rawFindings(raw)
		if !ok {
			return v, false
		}
		for _, f := range all {
			if strings.TrimSpace(f.Title) != "" || strings.TrimSpace(f.Evidence) != "" {
				v.Findings = append(v.Findings, f)
			}
		}
	}
	if raw := fields["patch_plan"]; raw != nil {
		_ = json.Unmarshal(raw, &v.PatchPlan)
	}
	return v, true
}
func severityRank(s string) int {
	switch s {
	case "Critical":
		return 0
	case "High":
		return 1
	case "Medium":
		return 2
	}
	return 3
}
func dedupeFindings(all []skillmodel.SkillFinding) []skillmodel.SkillFinding {
	seen := map[string]bool{}
	out := []skillmodel.SkillFinding{}
	for _, f := range all {
		key := names.Lower(f.Code) + "|" + names.Lower(f.Title)
		if !seen[key] {
			seen[key] = true
			out = append(out, f)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return severityRank(out[i].Severity) < severityRank(out[j].Severity) })
	return out
}
func mergeSummary(report skillmodel.SkillStaticReport, all []skillmodel.SkillFinding) skillmodel.SkillReviewSummary {
	out := skillmodel.SkillReviewSummary{Verdict: report.Verdict, AverageScore: report.AverageScore, Scorecard: append([]skillmodel.SkillScoreRow{}, report.Scorecard...), Findings: dedupeFindings(append(append([]skillmodel.SkillFinding{}, report.Findings...), all...)), PatchPlan: []string{}}
	for _, f := range out.Findings {
		if f.Severity != "Critical" && f.Severity != "High" {
			continue
		}
		step := f.Fix
		if strings.TrimSpace(step) == "" {
			step = f.Title
		}
		out.PatchPlan = append(out.PatchPlan, step)
		if len(out.PatchPlan) == 5 {
			break
		}
	}
	return out
}
func findingsPath(temp, review string, index uint64) string {
	return transcript.JoinPath(temp, fmt.Sprintf("otto-skillreview-%s-%d-%s.json", review, index, core.NewID()))
}
