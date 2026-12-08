package skillevalcore

import (
	"bytes"
	"encoding/json"
	"os"
	"otto/internal/serdejson"
	"otto/internal/skillmodel"
	"strings"
	"unicode/utf8"
)

var findingSchema = serdejson.Schema{Name: "RawFinding", Fields: []serdejson.Field{
	{Name: "severity", Kind: serdejson.String, Default: true}, {Name: "issue", Kind: serdejson.String, Default: true}, {Name: "body", Kind: serdejson.String, Default: true}, {Name: "message", Kind: serdejson.String, Default: true}, {Name: "suggestion", Kind: serdejson.String, Default: true}, {Name: "fix", Kind: serdejson.String, Default: true}, {Name: "location", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "path", Kind: serdejson.String, Nullable: true, Default: true},
}}

func textField(m map[string]json.RawMessage, key string) string {
	var s string
	_ = json.Unmarshal(m[key], &s)
	return s
}
func optionalField(m map[string]json.RawMessage, key string) *string {
	raw := m[key]
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil
	}
	s := textField(m, key)
	return &s
}
func firstNonempty(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// Findings first materialize a source Value (strict complete-prefix validation,
// duplicate-last-wins), then deserialize each item as RawFinding. This differs
// intentionally from Improvement's direct typed struct visitor.
func ParseFindings(text string) ([]skillmodel.EvalFinding, bool) {
	start := strings.IndexAny(text, "[{")
	if start < 0 {
		return nil, false
	}
	raw, _, err := serdejson.DecodeFieldPrefix([]byte(text[start:]), serdejson.Field{Kind: serdejson.Value})
	if err != nil {
		return nil, false
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) > 0 && raw[0] == '{' {
		var m map[string]json.RawMessage
		if json.Unmarshal(raw, &m) != nil {
			return nil, false
		}
		raw = bytes.TrimSpace(m["findings"])
	}
	if len(raw) == 0 || raw[0] != '[' {
		return nil, false
	}
	var values []json.RawMessage
	if json.Unmarshal(raw, &values) != nil {
		return nil, false
	}
	out := make([]skillmodel.EvalFinding, 0, len(values))
	for _, v := range values {
		v = bytes.TrimSpace(v)
		if len(v) > 0 && v[0] == '{' {
			var m map[string]json.RawMessage
			if json.Unmarshal(v, &m) != nil {
				return nil, false
			}
			v, _ = json.Marshal(m)
		}
		fields, e := serdejson.Parse(v, findingSchema)
		if e != nil {
			return nil, false
		}
		issue := firstNonempty(textField(fields, "issue"), textField(fields, "body"), textField(fields, "message"))
		if issue == "" {
			return nil, false
		}
		severity := "info"
		if _, ok := fields["severity"]; ok {
			severity = textField(fields, "severity")
		}
		location := optionalField(fields, "location")
		if location == nil {
			location = optionalField(fields, "path")
		}
		out = append(out, skillmodel.EvalFinding{Severity: severity, Issue: issue, Suggestion: firstNonempty(textField(fields, "suggestion"), textField(fields, "fix")), Location: location})
	}
	return out, true
}
func CaptureOutputReady(text string, findingsMode bool) bool {
	if !findingsMode {
		return true
	}
	_, ok := ParseFindings(text)
	return ok
}
func ReadCaptureOutput(path string, findingsMode bool) (string, bool) {
	raw, e := os.ReadFile(path)
	if e != nil || !utf8.Valid(raw) {
		return "", false
	}
	text := string(raw)
	if !CaptureOutputReady(text, findingsMode) {
		return "", false
	}
	_ = os.Remove(path)
	return text, true
}

type Improvement struct {
	BaseIter       *uint32
	Skill, Summary string
}

func ParseImprovement(text string) (Improvement, bool) {
	start, end := strings.IndexByte(text, '{'), strings.LastIndexByte(text, '}')
	if start < 0 || end < start {
		return Improvement{}, false
	}
	s := serdejson.Schema{Name: "RawImprovement", Fields: []serdejson.Field{{Name: "base_iter", Kind: serdejson.Uint32, Nullable: true, Default: true}, {Name: "skill", Kind: serdejson.String, Default: true}, {Name: "summary", Kind: serdejson.String, Default: true}}}
	f, e := serdejson.Parse([]byte(text[start:end+1]), s)
	if e != nil {
		return Improvement{}, false
	}
	v := Improvement{Skill: textField(f, "skill"), Summary: textField(f, "summary")}
	if raw := f["base_iter"]; len(raw) > 0 && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		var n uint32
		if json.Unmarshal(raw, &n) != nil {
			return Improvement{}, false
		}
		v.BaseIter = &n
	}
	return v, true
}
