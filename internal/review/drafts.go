package review

import (
	"encoding/json"
	"errors"
	"strings"

	"otto/internal/core"
	"otto/internal/serdejson"
)

var draftSchema = serdejson.Schema{Name: "DraftComment", Fields: []serdejson.Field{
	{Name: "path", Kind: serdejson.String, Nullable: true, Default: true},
	{Name: "line", Kind: serdejson.Uint32, Nullable: true, Default: true},
	{Name: "line_end", Kind: serdejson.Uint32, Nullable: true, Default: true},
	{Name: "severity", Kind: serdejson.String, Default: true},
	{Name: "body", Kind: serdejson.String, Required: true},
	{Name: "category", Kind: serdejson.String, Nullable: true, Default: true},
	{Name: "title", Kind: serdejson.String, Nullable: true, Default: true},
	{Name: "evidence", Kind: serdejson.String, Nullable: true, Default: true},
	{Name: "reasoning", Kind: serdejson.String, Nullable: true, Default: true},
	{Name: "suggested_fix", Kind: serdejson.String, Nullable: true, Default: true},
}}

func (d *DraftComment) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, draftSchema)
	if e != nil {
		return e
	}
	selected, e2 := json.Marshal(fields)
	if e2 != nil {
		return e2
	}
	type plain DraftComment
	out := plain{Severity: "info"}
	if e := json.Unmarshal(selected, &out); e != nil {
		return e
	}
	*d = DraftComment(out)
	return nil
}
func ParseDraftComments(_ string, text string) []DraftComment {
	s := trim(text)
	for strings.HasPrefix(s, "```json") {
		s = strings.TrimPrefix(s, "```json")
	}
	for strings.HasPrefix(s, "```") {
		s = strings.TrimPrefix(s, "```")
	}
	for strings.HasSuffix(s, "```") {
		s = strings.TrimSuffix(s, "```")
	}
	s = trim(s)
	start := strings.IndexByte(s, '[')
	if start < 0 {
		start = 0
	}
	end := strings.LastIndexByte(s, ']')
	if end < 0 {
		end = len(s)
	} else {
		end++
	}
	if start >= end {
		return []DraftComment{}
	}
	raw := []byte(s[start:end])
	_, n, e := serdejson.DecodeFieldPrefix(raw, serdejson.Field{Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &draftSchema}})
	if e != nil || trim(string(raw[n:])) != "" {
		return []DraftComment{}
	}
	var out []DraftComment
	if json.Unmarshal(raw, &out) != nil {
		return []DraftComment{}
	}
	return out
}
func samePtr[T comparable](a, b *T) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}
func SameDraftComment(k Comment, c DraftComment) bool {
	if !samePtr(k.Path, c.Path) {
		return false
	}
	if k.Line != nil && samePtr(k.Line, c.Line) {
		return true
	}
	return strings.Join(strings.Fields(k.Body), " ") == strings.Join(strings.Fields(c.Body), " ")
}
func RunComplete(rows []AgentState, fallback bool) bool {
	if fallback {
		return false
	}
	for _, a := range rows {
		if a.Status != "done" && a.Status != "skipped" || strings.HasPrefix(a.Note, "partial") {
			return false
		}
	}
	return true
}
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}
func SeverityRank(s string) uint8 {
	switch asciiLower(trim(s)) {
	case "critical", "blocker":
		return 0
	case "bug", "high", "error", "major":
		return 1
	case "warn", "warning", "medium":
		return 2
	case "minor", "low":
		return 3
	default:
		return 4
	}
}
func IsBlockingSeverity(s string) bool { return SeverityRank(s) < 2 }
func InlineAnchorRejected(e error) bool {
	var c core.Error
	if !errors.As(e, &c) {
		return false
	}
	return c.Kind == core.Conflict || (c.Kind == core.Upstream || c.Kind == core.Invalid) && strings.Contains(c.Detail, " 400:")
}
func GeneralCommentBody(c Comment) string {
	if c.Path == nil {
		return c.Body
	}
	if c.Line == nil {
		return "**`" + *c.Path + "`**\n\n" + c.Body
	}
	return "**`" + *c.Path + ":" + formatUint(uint64(*c.Line)) + "`**\n\n" + c.Body
}
func LabelFindingsWithLens(findings []Finding) []Finding {
	out := make([]Finding, len(findings))
	for i, f := range findings {
		f = cloneFinding(f)
		if f.Lens != nil && *f.Lens != "" {
			f.Body = "[lens: " + *f.Lens + "] " + f.Body
		}
		out[i] = f
	}
	return out
}
func clonePointer[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
func cloneFinding(f Finding) Finding {
	f.Path = clonePointer(f.Path)
	f.Line = clonePointer(f.Line)
	f.LineEnd = clonePointer(f.LineEnd)
	f.Lens = clonePointer(f.Lens)
	return f
}
