package review

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"otto/internal/agentrun"
	"otto/internal/orderedjson"
	"otto/internal/transcript"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf8"
)

const WaitingIdleSeconds uint64 = 120
const StuckIdleSeconds uint64 = 900
const PromptLandWaitSeconds uint64 = 120

func EffectiveMaxAttempts(override *uint32) uint32 {
	if override != nil {
		return *override
	}
	return 3
}
func FindingsPathIn(dir, id string, index uint64) string {
	return transcript.JoinPath(dir, fmt.Sprintf("otto-review-%s-%d.json", id, index))
}
func LensFindingsPathIn(dir, id string, index uint64, slug string) string {
	return transcript.JoinPath(dir, fmt.Sprintf("otto-review-%s-%d-%s.json", id, index, slug))
}
func PromptPathIn(dir, id string, index uint64) string {
	return transcript.JoinPath(dir, fmt.Sprintf("otto-review-%s-%d.prompt", id, index))
}
func RemoveLensFindingsFilesIn(dir, id string, index uint64) {
	prefix := fmt.Sprintf("otto-review-%s-%d-", id, index)
	entries, e := os.ReadDir(dir)
	if e != nil {
		return
	}
	for _, entry := range entries {
		n := strings.ToValidUTF8(entry.Name(), "�")
		if strings.HasPrefix(n, prefix) && strings.HasSuffix(n, ".json") {
			_ = syscall.Unlink(transcript.JoinPath(dir, entry.Name()))
		}
	}
}
func AugmentPrompt(base, path string) string {
	return base + "\n\n---\nWhen you have finished reviewing, write your findings as a JSON array (the exact schema described above) to this absolute file path, overwriting any existing content:\n\n" + path + "\n\nWrite ONLY the JSON array (no prose, no markdown fence). Write the complete array to a sibling temporary file, then atomically rename it to the path above as your final action."
}
func ReviewSkillsExtraDirs(provider string, dir *string) []string {
	if dir == nil || *dir == "" || provider != "claude" {
		return nil
	}
	return []string{*dir}
}
func ReviewSessionMeta(id string, index uint64, subagents bool) *orderedjson.Object {
	o := orderedjson.New()
	o.Set("source", "review")
	o.Set("review_id", id)
	o.Set("agent_index", json.Number(strconv.FormatUint(index, 10)))
	o.Set("read_only", true)
	o.Set("project_settings", false)
	if subagents {
		o.Set("allow_subagents", true)
	}
	return o
}
func numericPrefix(s string) *uint32 {
	s = strings.TrimLeft(trim(s), "Ll#")
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	n, e := strconv.ParseUint(s[:i], 10, 32)
	if e != nil {
		return nil
	}
	v := uint32(n)
	return &v
}
func findingLine(v any) *uint32 {
	if s, ok := v.(string); ok {
		return numericPrefix(s)
	}
	var f float64
	switch n := v.(type) {
	case json.Number:
		if u, e := strconv.ParseUint(string(n), 10, 64); e == nil {
			if u > math.MaxUint32 {
				return nil
			}
			v := uint32(u)
			return &v
		}
		var e error
		f, e = strconv.ParseFloat(string(n), 64)
		if e != nil {
			return nil
		}
	case float64:
		f = n
	default:
		return nil
	}
	if math.IsNaN(f) || f < 0 || f >= float64(uint64(math.MaxUint32)+1) {
		return nil
	}
	v32 := uint32(f)
	return &v32
}
func numberText(v any) (string, bool) {
	switch v.(type) {
	case json.Number, float64:
		raw, e := orderedjson.Marshal(v)
		return string(raw), e == nil
	}
	return "", false
}
func findingString(o *orderedjson.Object, k string) *string {
	v, ok := o.Get(k)
	if !ok {
		return nil
	}
	if s, ok := v.(string); ok {
		return &s
	}
	if s, ok := numberText(v); ok {
		return &s
	}
	return nil
}
func rawFinding(o *orderedjson.Object) Finding {
	var f Finding
	canonical := findingString(o, "path")
	if canonical == nil {
		canonical = findingString(o, "file")
	}
	if canonical != nil && trim(*canonical) != "" {
		f.Path = canonical
	}
	lineRaw, _ := o.Get("line")
	f.Line = findingLine(lineRaw)
	endRaw, _ := o.Get("line_end")
	f.LineEnd = findingLine(endRaw)
	otherRaw, _ := o.Get("end_line")
	otherEnd := findingLine(otherRaw)
	if f.LineEnd == nil {
		f.LineEnd = otherEnd
	}
	if f.LineEnd == nil {
		if s, ok := lineRaw.(string); ok {
			if i := strings.IndexAny(s, "-–:"); i >= 0 {
				_, n := utf8.DecodeRuneInString(s[i:])
				f.LineEnd = numericPrefix(s[i+n:])
			}
		}
	}
	severity := "info"
	if s := findingString(o, "severity"); s != nil {
		severity = *s
	} else if v, _ := o.Get("severity"); v != nil {
		if b, ok := v.(bool); ok {
			severity = strconv.FormatBool(b)
		}
	}
	switch asciiLower(trim(severity)) {
	case "blocker", "critical", "bug", "error", "high":
		f.Severity = "bug"
	case "major", "warn", "warning", "medium":
		f.Severity = "warn"
	case "minor", "nit", "suggestion", "low", "info", "note":
		f.Severity = "info"
	default:
		f.Severity = severity
	}
	if body := findingString(o, "body"); body != nil {
		f.Body = *body
	}
	if trim(f.Body) == "" {
		for _, k := range []string{"summary", "description", "message", "comment", "issue", "details", "detail", "title"} {
			if s := findingString(o, k); s != nil && trim(*s) != "" {
				f.Body = *s
				break
			}
		}
	}
	if s := findingString(o, "failure_scenario"); s != nil && trim(*s) != "" {
		f.Body += "\n\nFailure scenario: " + *s
	}
	s := findingString(o, "suggested_fix")
	if s == nil {
		s = findingString(o, "fix")
	}
	if s != nil && trim(*s) != "" {
		f.Body += "\n\nSuggested fix: " + *s
	}
	if lens := findingString(o, "lens"); lens != nil {
		if slug := SanitizeLensSlug(*lens); slug != "" {
			f.Lens = &slug
		}
	}
	return f
}

// ParseFindingsArray distinguishes a complete empty result from absent/invalid JSON.
// Source parses Vec<Value> first: unknown overflow/surrogates reject that whole array,
// duplicate object keys are last-wins, and only then each object is coerced independently.
func ParseFindingsArray(text string) ([]Finding, bool) {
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
	start, end := strings.IndexByte(s, '['), strings.LastIndexByte(s, ']')
	if start < 0 || end < start {
		return nil, false
	}
	value, e := orderedjson.Decode([]byte(s[start : end+1]))
	if e != nil {
		return nil, false
	}
	items, ok := value.([]any)
	if !ok {
		return nil, false
	}
	out := []Finding{}
	for _, item := range items {
		if o, ok := item.(*orderedjson.Object); ok {
			out = append(out, rawFinding(o))
		}
	}
	return out, true
}
func ParseFindings(text string) []Finding {
	f, ok := ParseFindingsArray(text)
	if !ok {
		return []Finding{}
	}
	return f
}
func MergeLensFiles(findings *[]Finding, files []agentrun.LensFile) []string {
	missing := []string{}
	for _, file := range files {
		merged := false
		for _, f := range *findings {
			if f.Lens != nil && *f.Lens == file.Slug {
				merged = true
				break
			}
		}
		if merged {
			continue
		}
		b, e := os.ReadFile(file.Path)
		if e != nil || !utf8.Valid(b) {
			missing = append(missing, file.Slug)
			continue
		}
		extra, ok := ParseFindingsArray(string(b))
		if !ok {
			missing = append(missing, file.Slug)
			continue
		}
		for _, f := range extra {
			if f.Lens == nil {
				s := file.Slug
				f.Lens = &s
			}
			duplicate := false
			for _, old := range *findings {
				if samePtr(old.Path, f.Path) && samePtr(old.Line, f.Line) && trim(old.Body) == trim(f.Body) {
					duplicate = true
					break
				}
			}
			if !duplicate {
				*findings = append(*findings, f)
			}
		}
	}
	return missing
}
func PartialOrCountNote(count uint64, missing []string) string {
	plural := "s"
	if count == 1 {
		plural = ""
	}
	base := fmt.Sprintf("%d finding%s", count, plural)
	if len(missing) == 0 {
		return base
	}
	lensPlural := "es"
	if len(missing) == 1 {
		lensPlural = ""
	}
	return "partial — " + base + "; lens" + lensPlural + " not finished: " + strings.Join(missing, ", ")
}
func ReviewErrorNote(reason agentrun.FailReason) string {
	switch reason {
	case agentrun.Stuck:
		return "stuck — no output for 15m"
	case agentrun.Timeout:
		return "timed out (grace period elapsed and the agent went quiet)"
	case agentrun.Exited:
		return "session exited before writing findings"
	case agentrun.SessionGone:
		return "session is no longer live"
	case agentrun.CreateFailed:
		return "could not start"
	case agentrun.Stopped:
		return "stopped by user"
	case agentrun.Superseded:
		return "skipped — this lens was already covered by a sibling reviewer"
	default:
		return "unknown error"
	}
}
func LensCoveredBy(rows []AgentState, index uint64) *string {
	if index >= uint64(len(rows)) || rows[int(index)].Lens == "" {
		return nil
	}
	for i, row := range rows {
		if uint64(i) != index && row.Lens == rows[int(index)].Lens && row.Status == "done" {
			s := row.Provider
			return &s
		}
	}
	return nil
}
func StopAction(resumable bool) string {
	if resumable {
		return "suspend"
	}
	return "kill"
}
func UserRecordAfter(path string, offset uint64) bool {
	f, e := os.Open(path)
	if e != nil {
		return false
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil || info.Size() < 0 || uint64(info.Size()) <= offset || offset > math.MaxInt64 {
		return false
	}
	if _, e = f.Seek(int64(offset), io.SeekStart); e != nil {
		return false
	}
	b, e := io.ReadAll(io.LimitReader(f, info.Size()-int64(offset)))
	return e == nil && bytes.Contains(b, []byte(`"type":"user"`))
}
