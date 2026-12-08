package vault

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// RewriteLinks splices only target bytes; all surrounding source bytes survive.
func RewriteLinks(content string, f func(kind, raw string) *string) string {
	y, body := SplitFrontmatter(content)
	var out strings.Builder
	out.Grow(len(content) + 64)
	if y != nil {
		out.WriteString(content[:len(content)-len(body)])
	}
	var active *fence
	for _, line := range splitInclusive(body) {
		text := strings.TrimSuffix(line, "\n")
		nl := line[len(text):]
		trim := strings.TrimLeftFunc(text, unicode.IsSpace)
		skip := false
		if active != nil {
			if fenceCloses(trim, active) {
				active = nil
			}
			skip = true
		} else if active = fenceOpen(trim); active != nil {
			skip = true
		}
		if skip {
			out.WriteString(text)
		} else {
			out.WriteString(rewriteLine(text, f))
		}
		out.WriteString(nl)
	}
	return out.String()
}
func rewriteLine(line string, f func(string, string) *string) string {
	var out strings.Builder
	for i := 0; i < len(line); {
		c := line[i]
		if c == '`' {
			end := codeSpanEnd(line, i)
			out.WriteString(line[i:end])
			i = end
			continue
		}
		if strings.HasPrefix(line[i:], "%%") {
			end := strings.Index(line[i+2:], "%%")
			if end < 0 {
				out.WriteString(line[i:])
				break
			}
			out.WriteString(line[i : i+end+4])
			i += end + 4
			continue
		}
		if strings.HasPrefix(line[i:], "[[") {
			end := strings.Index(line[i+2:], "]]")
			if end >= 0 {
				inner := line[i+2 : i+2+end]
				out.WriteString("[[")
				out.WriteString(rewriteWiki(inner, i > 0 && line[i-1] == '!', f))
				out.WriteString("]]")
				i += end + 4
				continue
			}
		}
		if c == '[' {
			if link, consumed := mdLink(line[i:]); consumed > 0 {
				chunk := line[i : i+consumed]
				if link != nil {
					if raw := f("md", link.RawTarget); raw != nil {
						close := strings.IndexByte(chunk[1:], ']') + 1
						destStart := close + 2
						dest := chunk[destStart : len(chunk)-1]
						start, end, angle := mdPathSpan(dest)
						encoded := *raw
						if !angle {
							encoded = PercentEncodeSpaces(encoded)
						}
						out.WriteString(chunk[:destStart+start])
						out.WriteString(encoded)
						out.WriteString(chunk[destStart+end:])
						i += consumed
						continue
					}
				}
				out.WriteString(chunk)
				i += consumed
				continue
			}
		}
		_, n := utf8.DecodeRuneInString(line[i:])
		out.WriteString(line[i : i+n])
		i += n
	}
	return out.String()
}
func mdPathSpan(dest string) (int, int, bool) {
	lead := len(dest) - len(strings.TrimLeftFunc(dest, unicode.IsSpace))
	angle := strings.HasPrefix(dest[lead:], "<")
	start := lead
	if angle {
		start++
	}
	inner := dest[start:]
	end := len(strings.TrimRightFunc(inner, unicode.IsSpace))
	if angle {
		if p := strings.IndexByte(inner, '>'); p >= 0 && p < end {
			end = p
		}
	}
	if p := strings.Index(inner, " \""); p >= 0 && p < end {
		end = p
	}
	if p := strings.IndexByte(inner[:end], '#'); p >= 0 {
		end = p
	}
	pathLen := len(strings.TrimRightFunc(inner[:end], unicode.IsSpace))
	return start, start + pathLen, angle
}
func rewriteWiki(inner string, embed bool, f func(string, string) *string) string {
	kind := "wiki"
	if embed {
		kind = "embed"
	}
	targetPart, alias, hasAlias := strings.Cut(inner, "|")
	target, anchor, hasAnchor := strings.Cut(targetPart, "#")
	out := target
	if t := strings.TrimSpace(target); t != "" {
		if v := f(kind, t); v != nil {
			out = *v
		}
	}
	if hasAnchor {
		out += "#" + anchor
	}
	if hasAlias {
		out += "|" + alias
	}
	return out
}
