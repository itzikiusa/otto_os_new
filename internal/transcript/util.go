package transcript

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"otto/internal/serdejson"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	ToolTextCap  = 64 * 1024
	ToolInputCap = 16 * 1024
)

func U64Of(v any, key string) *uint64 {
	n, ok := at(v, key).(json.Number)
	if !ok {
		return nil
	}
	if n, err := strconv.ParseUint(string(n), 10, 64); err == nil {
		return &n
	}
	f, err := strconv.ParseFloat(string(n), 64)
	if err != nil || math.IsInf(f, 0) || math.IsNaN(f) || f < 0 || f >= float64(^uint64(0)) {
		return nil
	}
	u := uint64(f)
	return &u
}
func Clip(s string, max int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max < 0 {
		max = 0
	}
	return string(r[:max]) + "…"
}
func FirstLine(s string, max int) string {
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return Clip(line, max)
		}
	}
	return ""
}
func Basename(path string) string {
	if i := strings.LastIndexAny(path, "/\\"); i >= 0 {
		return path[i+1:]
	}
	return path
}
func CapText(s string) (string, bool) {
	if len(s) <= ToolTextCap {
		return s, false
	}
	end := ToolTextCap
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end] + "\n… [truncated]", true
}
func (r *ToolResult) Cap() {
	if r.Text != nil {
		v, cut := CapText(*r.Text)
		r.Text = &v
		r.Truncated = r.Truncated || cut
	}
	if r.Patch != nil {
		v, cut := CapText(*r.Patch)
		r.Patch = &v
		r.Truncated = r.Truncated || cut
	}
}
func ClipInput(input any) any {
	raw := SourceJSON(input)
	if len(raw) <= ToolInputCap {
		return input
	}
	return map[string]any{"_truncated": true, "bytes": uint64(len(raw)), "preview": Clip(string(raw), 4000)}
}

// SourceJSON serializes source Values with sorted object keys, minimal string
// escaping and the shared serde number formatter. Model fields first pass
// through their wire serializer, so enum tags/nulls remain authoritative.
func SourceJSON(value any) []byte {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var v any
	if decoder.Decode(&v) != nil {
		return nil
	}
	var out bytes.Buffer
	writeSourceJSON(&out, v)
	return out.Bytes()
}
func writeSourceJSON(out *bytes.Buffer, v any) {
	switch x := v.(type) {
	case nil:
		out.WriteString("null")
	case bool:
		out.WriteString(strconv.FormatBool(x))
	case string:
		sourceString(out, x)
	case json.Number:
		n, err := serdejson.NormalizeNumber(string(x))
		if err == nil {
			out.WriteString(string(n))
		}
	case []any:
		out.WriteByte('[')
		for i, v := range x {
			if i > 0 {
				out.WriteByte(',')
			}
			writeSourceJSON(out, v)
		}
		out.WriteByte(']')
	case map[string]any:
		out.WriteByte('{')
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for i, k := range keys {
			if i > 0 {
				out.WriteByte(',')
			}
			sourceString(out, k)
			out.WriteByte(':')
			writeSourceJSON(out, x[k])
		}
		out.WriteByte('}')
	}
}
func sourceString(out *bytes.Buffer, s string) {
	out.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"', '\\':
			out.WriteByte('\\')
			out.WriteRune(r)
		case '\b':
			out.WriteString(`\b`)
		case '\t':
			out.WriteString(`\t`)
		case '\n':
			out.WriteString(`\n`)
		case '\f':
			out.WriteString(`\f`)
		case '\r':
			out.WriteString(`\r`)
		default:
			if r < 32 {
				fmt.Fprintf(out, `\u%04x`, r)
			} else {
				out.WriteRune(r)
			}
		}
	}
	out.WriteByte('"')
}
func ExtractPseudoTags(text string) (string, []SystemNote) {
	tags := []struct {
		tag  string
		kind SystemNoteKind
	}{{"system-reminder", NoteSystemReminder}, {"task-notification", NoteTaskNotification}, {"local-command-stdout", NoteCommand}, {"local-command-caveat", NoteCommand}, {"command-message", NoteCommand}, {"command-args", NoteCommand}, {"command-name", NoteCommand}}
	out := text
	notes := []SystemNote{}
	var name, args *string
	for _, t := range tags {
		open, close := "<"+t.tag+">", "</"+t.tag+">"
		for {
			start := strings.Index(out, open)
			if start < 0 {
				break
			}
			rel := strings.Index(out[start+len(open):], close)
			if rel < 0 {
				break
			}
			bodyStart := start + len(open)
			bodyEnd := bodyStart + rel
			body := strings.TrimSpace(out[bodyStart:bodyEnd])
			out = out[:start] + out[bodyEnd+len(close):]
			switch t.tag {
			case "command-name":
				name = &body
			case "command-args":
				args = &body
			default:
				var bodyPtr *string
				if body != "" {
					c := Clip(body, 4000)
					bodyPtr = &c
				}
				notes = append(notes, SystemNote{Kind: t.kind, Title: pseudoTitle(t.tag, body), Body: bodyPtr})
			}
		}
	}
	if name != nil {
		title := *name
		if args != nil && *args != "" {
			title += " " + Clip(*args, 120)
		}
		notes = append([]SystemNote{{Kind: NoteCommand, Title: title}}, notes...)
	}
	lines := strings.Split(out, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	for i, line := range lines {
		lines[i] = strings.TrimRightFunc(strings.TrimSuffix(line, "\r"), unicode.IsSpace)
	}
	return strings.TrimSpace(strings.Join(lines, "\n")), notes
}
func pseudoTitle(tag, body string) string {
	switch tag {
	case "system-reminder":
		return "System reminder"
	case "task-notification":
		if v := InnerTag(body, "summary"); v != nil {
			return "Task: " + Clip(*v, 120)
		}
		return "Task notification"
	case "local-command-stdout":
		return "Command output"
	case "local-command-caveat":
		return "Command caveat"
	case "command-message":
		return Clip(body, 120)
	}
	return tag
}
func InnerTag(s, tag string) *string {
	v, _, ok := tagValue(s, tag, 0)
	if !ok {
		return nil
	}
	v = strings.TrimSpace(v)
	return &v
}
func StructuredPatchToUnified(patch any, file *string) *string {
	hunks, ok := patch.([]any)
	if !ok || len(hunks) == 0 {
		return nil
	}
	var out strings.Builder
	if file != nil {
		fmt.Fprintf(&out, "--- a/%s\n+++ b/%s\n", *file, *file)
	}
	for _, h := range hunks {
		values := []uint64{}
		for _, key := range []string{"oldStart", "oldLines", "newStart", "newLines"} {
			v := U64Of(h, key)
			n := uint64(0)
			if v != nil {
				n = *v
			}
			values = append(values, n)
		}
		fmt.Fprintf(&out, "@@ -%d,%d +%d,%d @@\n", values[0], values[1], values[2], values[3])
		lines, _ := at(h, "lines").([]any)
		for _, line := range lines {
			if s, ok := line.(string); ok {
				out.WriteString(s)
				out.WriteByte('\n')
			}
		}
	}
	v := out.String()
	return &v
}
func PRURLs(text string) []string {
	out := []string{}
	for _, tok := range strings.FieldsFunc(text, func(c rune) bool { return unicode.IsSpace(c) || strings.ContainsRune("()<>\"'`,", c) }) {
		tok = strings.TrimRight(tok, ".;:]*")
		if !strings.HasPrefix(tok, "https://") {
			continue
		}
		if !strings.Contains(tok, "/pull/") && !strings.Contains(tok, "/pull-requests/") && !strings.Contains(tok, "/merge_requests/") {
			continue
		}
		parts := strings.Split(tok, "/")
		number := parts[len(parts)-1]
		if number == "" {
			continue
		}
		digits := true
		for _, c := range number {
			if c < '0' || c > '9' {
				digits = false
			}
		}
		if !digits {
			continue
		}
		exists := false
		for _, v := range out {
			if v == tok {
				exists = true
			}
		}
		if !exists {
			out = append(out, tok)
		}
	}
	return out
}
func PRLabel(url string) string {
	for strings.HasPrefix(url, "https://") {
		url = strings.TrimPrefix(url, "https://")
	}
	parts := strings.Split(url, "/")
	number := parts[len(parts)-1]
	if len(parts) >= 3 {
		return parts[1] + "/" + parts[2] + "#" + number
	}
	return "PR #" + number
}
func MIMEForPath(path string) *string {
	parts := strings.Split(path, ".")
	ext := strings.ToLower(parts[len(parts)-1])
	var mime string
	switch ext {
	case "html", "htm":
		mime = "text/html"
	case "md", "markdown":
		mime = "text/markdown"
	case "png":
		mime = "image/png"
	case "jpg", "jpeg":
		mime = "image/jpeg"
	case "gif":
		mime = "image/gif"
	case "webp":
		mime = "image/webp"
	case "svg":
		mime = "image/svg+xml"
	case "pdf":
		mime = "application/pdf"
	case "csv":
		mime = "text/csv"
	case "json":
		mime = "application/json"
	case "txt", "log":
		mime = "text/plain"
	default:
		return nil
	}
	return &mime
}
func FormatRFC3339Millis(ms int64) string {
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z")
}
