package vault

import (
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"
)

// SplitFrontmatter returns nil for an absent or unterminated block. The body
// always remains a suffix of content, preserving the source byte-splice rule.
func SplitFrontmatter(content string) (*string, string) {
	if !strings.HasPrefix(content, "---") {
		return nil, content
	}
	rest := content[3:]
	rest = strings.TrimPrefix(rest, "\r")
	if !strings.HasPrefix(rest, "\n") {
		return nil, content
	}
	rest = rest[1:]
	offset := 0
	for _, line := range splitInclusive(rest) {
		t := strings.TrimRightFunc(line, unicode.IsSpace)
		if t == "---" || t == "..." {
			y := rest[:offset]
			return &y, rest[offset+len(line):]
		}
		offset += len(line)
	}
	return nil, content
}
func splitInclusive(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.SplitAfter(s, "\n")
	if parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	return parts
}
func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
func strField(v any) *string {
	switch x := v.(type) {
	case string:
		return optional(strings.TrimSpace(x))
	case json.Number:
		s := string(x)
		return &s
	}
	return nil
}
func stringList(v any) []string {
	out := []string{}
	add := func(s string) {
		s = strings.TrimLeft(strings.TrimSpace(s), "#")
		if s != "" && !contains(out, s) {
			out = append(out, s)
		}
	}
	switch x := v.(type) {
	case string:
		for _, s := range strings.Split(x, ",") {
			add(s)
		}
	case []any:
		for _, v := range x {
			switch x := v.(type) {
			case string:
				add(x)
			case json.Number:
				add(string(x))
			}
		}
	}
	return out
}
func contains(items []string, s string) bool {
	for _, x := range items {
		if x == s {
			return true
		}
	}
	return false
}

func ParseNote(content string) ParsedNote {
	return parseNoteWithBody(content, nil)
}

func parseNoteWithBody(content string, project func(string) (NoteBodyProjection, bool)) ParsedNote {
	out := ParsedNote{Frontmatter: json.RawMessage("null"), Tags: []string{}, Aliases: []string{}, Headings: []Heading{}, Links: []OutgoingLink{}}
	y, body := SplitFrontmatter(content)
	if y != nil {
		out.HasFrontmatter = true
		raw, e := parseYAML(*y)
		_, mapping := raw.(yamlMap)
		if e != nil || !mapping {
			out.ParseError = true
		} else {
			value, ok := yamlJSON(raw)
			if !ok {
				value = nil
			}
			out.Frontmatter, _ = json.Marshal(value)
			if fm, ok := value.(map[string]any); ok {
				out.Title = strField(fm["title"])
				out.OKFType = strField(fm["type"])
				out.Description = strField(fm["description"])
				out.Tags = stringList(fm["tags"])
				aliases, exists := fm["aliases"]
				if !exists {
					aliases = fm["alias"]
				}
				out.Aliases = stringList(aliases)
			}
		}
	}
	if project != nil {
		if result, ok := project(body); ok {
			out.Headings, out.Links, out.WordCount = result.Headings, result.Links, result.WordCount
			for _, tag := range result.Tags {
				if !contains(out.Tags, tag) {
					out.Tags = append(out.Tags, tag)
				}
			}
			return out
		}
	}
	scanBody(body, &out)
	out.WordCount = uint64(len(strings.Fields(body)))
	return out
}

type fence struct {
	ch byte
	n  int
}

func fenceOpen(s string) *fence {
	if len(s) == 0 || (s[0] != '`' && s[0] != '~') {
		return nil
	}
	n := 0
	for n < len(s) && s[n] == s[0] {
		n++
	}
	if n < 3 {
		return nil
	}
	return &fence{s[0], n}
}
func fenceCloses(s string, f *fence) bool {
	n := 0
	for n < len(s) && s[n] == f.ch {
		n++
	}
	return n >= f.n && strings.TrimSpace(s[n:]) == ""
}
func backtickRun(s string, i int) int {
	n := 0
	for i+n < len(s) && s[i+n] == '`' {
		n++
	}
	return n
}
func codeSpanEnd(s string, i int) int {
	run := backtickRun(s, i)
	for j := i + run; j < len(s); {
		if s[j] == '`' {
			close := backtickRun(s, j)
			if close == run {
				return j + close
			}
			j += close
		} else {
			j++
		}
	}
	return i + run
}
func scanBody(body string, out *ParsedNote) {
	var active *fence
	for no, line := range splitInclusive(body) {
		line = strings.TrimSuffix(line, "\n")
		line = strings.TrimSuffix(line, "\r")
		trim := strings.TrimLeftFunc(line, unicode.IsSpace)
		if active != nil {
			if fenceCloses(trim, active) {
				active = nil
			}
			continue
		}
		if active = fenceOpen(trim); active != nil {
			continue
		}
		hashes := 0
		for hashes < len(trim) && trim[hashes] == '#' {
			hashes++
		}
		if hashes > 0 && hashes <= 6 && hashes < len(trim) && (trim[hashes] == ' ' || trim[hashes] == '\t') {
			out.Headings = append(out.Headings, Heading{uint8(hashes), strings.TrimSpace(trim[hashes+1:]), uint32(no)})
		}
		scanLine(line, out)
	}
}
func alphabetic(r rune) bool {
	return unicode.IsLetter(r) || unicode.Is(unicode.Properties["Other_Alphabetic"], r)
}
func alphanumeric(r rune) bool { return alphabetic(r) || unicode.IsNumber(r) }
func scanLine(line string, out *ParsedNote) {
	for i := 0; i < len(line); {
		c := line[i]
		if c == '`' {
			i = codeSpanEnd(line, i)
			continue
		}
		if strings.HasPrefix(line[i:], "%%") {
			end := strings.Index(line[i+2:], "%%")
			if end < 0 {
				break
			}
			i += end + 4
			continue
		}
		if strings.HasPrefix(line[i:], "[[") {
			end := strings.Index(line[i+2:], "]]")
			if end >= 0 {
				if l := wikilink(line[i+2:i+2+end], i > 0 && line[i-1] == '!'); l != nil {
					out.Links = append(out.Links, *l)
				}
				i += end + 4
				continue
			}
		}
		if c == '[' {
			if l, n := mdLink(line[i:]); n > 0 {
				if l != nil {
					out.Links = append(out.Links, *l)
				}
				i += n
				continue
			}
		}
		if c == '#' && (i == 0 || strings.ContainsRune(" \t(,[", rune(line[i-1]))) {
			rest := line[i+1:]
			taglen := 0
			alpha := false
			for _, r := range rest {
				if !alphanumeric(r) && r != '_' && r != '-' && r != '/' {
					break
				}
				taglen += utf8.RuneLen(r)
				alpha = alpha || alphabetic(r)
			}
			if taglen > 0 && alpha {
				tag := rest[:taglen]
				if !contains(out.Tags, tag) {
					out.Tags = append(out.Tags, tag)
				}
				i += 1 + taglen
				continue
			}
		}
		_, n := utf8.DecodeRuneInString(line[i:])
		i += n
	}
}
func wikilink(inner string, embed bool) *OutgoingLink {
	if strings.TrimSpace(inner) == "" {
		return nil
	}
	target, alias, hasAlias := strings.Cut(inner, "|")
	target, anchor, hasAnchor := strings.Cut(target, "#")
	target = strings.TrimSpace(target)
	if target == "" {
		return nil
	}
	l := &OutgoingLink{RawTarget: target, Kind: "wiki"}
	if embed {
		l.Kind = "embed"
	}
	if hasAlias {
		l.Alias = optional(strings.TrimSpace(alias))
	}
	if hasAnchor {
		l.Anchor = optional(strings.TrimSpace(anchor))
	}
	return l
}
func mdLink(s string) (*OutgoingLink, int) {
	if len(s) == 0 || s[0] != '[' {
		return nil, 0
	}
	close := strings.IndexByte(s[1:], ']')
	if close < 0 {
		return nil, 0
	}
	close++
	if close+1 >= len(s) || s[close+1] != '(' {
		return nil, 0
	}
	rest := s[close+2:]
	end := strings.IndexByte(rest, ')')
	if end < 0 {
		return nil, 0
	}
	raw := strings.TrimSpace(rest[:end])
	consumed := close + 2 + end + 1
	lower := asciiLower(raw)
	if raw == "" || strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "mailto:") || strings.HasPrefix(lower, "tel:") || strings.Contains(lower, "://") {
		return nil, consumed
	}
	target := strings.TrimSpace(strings.TrimRight(strings.TrimLeft(raw, "<"), ">"))
	if p := strings.Index(target, " \""); p >= 0 {
		target = strings.TrimSpace(target[:p])
	}
	if strings.HasPrefix(target, "#") {
		return nil, consumed
	}
	path, anchor, has := strings.Cut(target, "#")
	decoded := PercentDecode(path)
	if strings.TrimSpace(decoded) == "" {
		return nil, consumed
	}
	l := &OutgoingLink{RawTarget: decoded, Kind: "md", Alias: optional(s[1:close])}
	if has {
		l.Anchor = optional(anchor)
	}
	return l, consumed
}
func hex(c byte) int {
	if c >= '0' && c <= '9' {
		return int(c - '0')
	}
	if c >= 'a' && c <= 'f' {
		return int(c - 'a' + 10)
	}
	if c >= 'A' && c <= 'F' {
		return int(c - 'A' + 10)
	}
	return -1
}
func PercentDecode(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	b := make([]byte, 0, len(s))
	for i := 0; i < len(s); {
		if s[i] == '%' && i+2 < len(s) && hex(s[i+1]) >= 0 && hex(s[i+2]) >= 0 {
			b = append(b, byte(hex(s[i+1])*16+hex(s[i+2])))
			i += 3
		} else {
			b = append(b, s[i])
			i++
		}
	}
	if !utf8.Valid(b) {
		return s
	}
	return string(b)
}
func PercentEncodeSpaces(s string) string { return strings.ReplaceAll(s, " ", "%20") }
func DeriveTitle(n *ParsedNote, rel string) string {
	if n.Title != nil {
		return *n.Title
	}
	for _, h := range n.Headings {
		if h.Level == 1 && strings.TrimSpace(h.Text) != "" {
			return strings.TrimSpace(h.Text)
		}
	}
	base := basename(rel)
	stem := base
	if strings.HasSuffix(stem, ".md") || strings.HasSuffix(stem, ".MD") {
		stem = stem[:len(stem)-3]
	}
	lower := asciiLower(stem)
	if lower == "index" || lower == "log" {
		parts := strings.Split(rel, "/")
		if len(parts) > 1 && parts[len(parts)-2] != "" {
			parent := parts[len(parts)-2]
			if lower == "log" {
				return parent + " log"
			}
			return parent
		}
	}
	return stem
}
