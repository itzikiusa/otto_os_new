package issues

import (
	"fmt"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"strconv"
	"strings"
	"unicode/utf8"
)

// StorageToMarkdown preserves Confluence's forgiving import conversion. It is
// intentionally separate from the strict publish-time storage validator.
func StorageToMarkdown(input string) string { return storageMarkdown(input, asciiLower(input), 0) }
func storageMarkdown(input, lc string, depth int) string {
	var out strings.Builder
	stack := []bool{}
	counters := []int{}
	inPre := false
	sep := func() {
		s := out.String()
		if s != "" && !strings.HasSuffix(s, "\n") {
			out.WriteByte('\n')
		}
		if !strings.HasSuffix(out.String(), "\n\n") {
			out.WriteByte('\n')
		}
	}
	for pos := 0; pos < len(input); {
		if input[pos] != '<' {
			end := strings.IndexByte(input[pos:], '<')
			if end < 0 {
				end = len(input) - pos
			}
			out.WriteString(DecodeHTMLEntities(input[pos : pos+end]))
			pos += end
			continue
		}
		if strings.HasPrefix(lc[pos:], "<table") {
			sep()
			s, n := storageTable(input[pos:], lc[pos:])
			out.WriteString(s)
			pos += n
			continue
		}
		if strings.HasPrefix(lc[pos:], "<ac:structured-macro") {
			sep()
			s, n := storageMacro(input[pos:], lc[pos:], depth)
			out.WriteString(s)
			pos += n
			continue
		}
		if strings.HasPrefix(lc[pos:], "<ac:image") {
			s, n := storageImage(input[pos:], lc[pos:])
			out.WriteString(s)
			pos += n
			continue
		}
		end := strings.IndexByte(input[pos:], '>')
		if end < 0 {
			out.WriteString(DecodeHTMLEntities(input[pos:]))
			break
		}
		inner := input[pos+1 : pos+end]
		pos += end + 1
		close := strings.HasPrefix(inner, "/")
		if close {
			inner = inner[1:]
		}
		name := inner
		if i := strings.IndexFunc(name, func(r rune) bool { return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\v' || r == '\f' }); i >= 0 {
			name = name[:i]
		}
		name = asciiLower(name)
		switch name {
		case "h1", "h2", "h3", "h4", "h5", "h6":
			if !close {
				sep()
				out.WriteString(strings.Repeat("#", int(name[1]-'0')) + " ")
			} else {
				out.WriteByte('\n')
			}
		case "p":
			if !close {
				if out.Len() > 0 {
					sep()
				}
			} else if !strings.HasSuffix(out.String(), "\n") {
				out.WriteByte('\n')
			}
		case "br":
			out.WriteByte('\n')
		case "pre":
			if !close {
				sep()
				out.WriteString("```\n")
				inPre = true
			} else {
				if !strings.HasSuffix(out.String(), "\n") {
					out.WriteByte('\n')
				}
				out.WriteString("```\n")
				inPre = false
			}
		case "code":
			if !inPre {
				out.WriteByte('`')
			}
		case "strong", "b":
			out.WriteString("**")
		case "em", "i":
			out.WriteByte('*')
		case "blockquote":
			if !close {
				sep()
				out.WriteString("> ")
			} else if !strings.HasSuffix(out.String(), "\n") {
				out.WriteByte('\n')
			}
		case "ul", "ol":
			if !close {
				stack = append(stack, name == "ol")
				if name == "ol" {
					counters = append(counters, 0)
				}
			} else {
				if len(stack) > 0 {
					stack = stack[:len(stack)-1]
				}
				if name == "ol" && len(counters) > 0 {
					counters = counters[:len(counters)-1]
				}
				if len(stack) == 0 && !strings.HasSuffix(out.String(), "\n") {
					out.WriteByte('\n')
				}
			}
		case "li":
			if close {
				out.WriteByte('\n')
			} else {
				if len(stack) > 1 {
					out.WriteString(strings.Repeat("  ", len(stack)-1))
				}
				if len(stack) > 0 && stack[len(stack)-1] {
					if len(counters) > 0 {
						counters[len(counters)-1]++
						fmt.Fprintf(&out, "%d. ", counters[len(counters)-1])
					}
				} else {
					out.WriteString("- ")
				}
			}
		case "a":
			if !close {
				if n := strings.Index(input[pos:], "</a>"); n >= 0 {
					text := DecodeHTMLEntities(storageStripTags(input[pos : pos+n]))
					href := storageExtractAttr(inner, "href")
					if href == "" {
						out.WriteString(text)
					} else {
						out.WriteString("[" + text + "](" + href + ")")
					}
					pos += n + 4
				}
			}
		}
	}
	s := strings.TrimRight(out.String(), "\n")
	var collapsed strings.Builder
	run := 0
	for _, r := range s {
		if r == '\n' {
			run++
			if run > 2 {
				continue
			}
		} else {
			run = 0
		}
		collapsed.WriteRune(r)
	}
	return collapsed.String()
}
func storageTable(src, lc string) (string, int) {
	consumed := len(src)
	if i := strings.Index(lc, "</table>"); i >= 0 {
		consumed = i + 8
	}
	src = src[:consumed]
	lc = lc[:consumed]
	var rows [][]string
	for search := 0; search < len(src); {
		rel := strings.Index(lc[search:], "<tr")
		if rel < 0 {
			break
		}
		start := search + rel
		open := start + 3
		if n := strings.IndexByte(lc[start:], '>'); n >= 0 {
			open = start + n + 1
		}
		end := len(src)
		if n := strings.Index(lc[open:], "</tr>"); n >= 0 {
			end = open + n
		}
		row, lower := src[open:end], lc[open:end]
		var cells []string
		for p := 0; p < len(row); {
			a, b := strings.Index(lower[p:], "<td"), strings.Index(lower[p:], "<th")
			if a < 0 || (b >= 0 && b < a) {
				a = b
			}
			if a < 0 {
				break
			}
			start := p + a
			tagEnd := start + 3
			if n := strings.IndexByte(lower[start:], '>'); n >= 0 {
				tagEnd = start + n + 1
			}
			close := "</td>"
			if strings.HasPrefix(lower[start:], "<th") {
				close = "</th>"
			}
			end := len(row)
			if n := strings.Index(lower[tagEnd:], close); n >= 0 {
				end = tagEnd + n
			}
			cell := DecodeHTMLEntities(storageStripTags(row[tagEnd:end]))
			cell = strings.ReplaceAll(strings.ReplaceAll(cell, "|", `\|`), "\n", " ")
			cells = append(cells, strings.TrimSpace(cell))
			p = end + len(close)
		}
		if len(cells) > 0 {
			rows = append(rows, cells)
		}
		search = min(end+5, len(src))
	}
	if len(rows) == 0 {
		return "", consumed
	}
	width := 0
	for _, r := range rows {
		width = max(width, len(r))
	}
	var out strings.Builder
	emit := func(row []string) {
		out.WriteString("| ")
		for i := 0; i < width; i++ {
			if i < len(row) {
				out.WriteString(row[i])
			}
			if i+1 < width {
				out.WriteString(" | ")
			}
		}
		out.WriteString(" |\n")
	}
	emit(rows[0])
	sep := make([]string, width)
	for i := range sep {
		sep[i] = "---"
	}
	emit(sep)
	for _, r := range rows[1:] {
		emit(r)
	}
	return out.String(), consumed
}
func storageMacro(src, lc string, depth int) (string, int) {
	end := strings.Index(lc, "</ac:structured-macro>")
	if end < 0 {
		end = len(src)
	}
	consumed := end + len("</ac:structured-macro>")
	src, lc = src[:end], lc[:end]
	name := storageExtractAttr(src, "ac:name")
	kind := asciiLower(name)
	body := func(tags ...string) (string, string) {
		for _, tag := range tags {
			if p := strings.Index(lc, "<"+tag); p >= 0 {
				if n := strings.IndexByte(lc[p:], '>'); n >= 0 {
					start := p + n + 1
					if n := strings.Index(lc[start:], "</"+tag+">"); n >= 0 {
						return src[start : start+n], lc[start : start+n]
					}
				}
			}
		}
		return "", ""
	}
	param := func(want string) (string, bool) {
		for p := 0; p < len(lc); {
			n := strings.Index(lc[p:], "ac:parameter")
			if n < 0 {
				break
			}
			start := p + n
			lt := strings.LastIndexByte(src[:start], '<')
			if lt < 0 {
				lt = start
			}
			n = strings.IndexByte(lc[start:], '>')
			if n < 0 {
				break
			}
			end := start + n + 1
			if asciiLower(storageExtractAttr(src[lt+1:end-1], "ac:name")) == want {
				if n := strings.Index(lc[end:], "</ac:parameter>"); n >= 0 {
					return src[end : end+n], true
				}
			}
			p = end
		}
		return "", false
	}
	switch kind {
	case "code":
		lang, _ := param("language")
		b, _ := body("ac:plain-text-body", "ac:rich-text-body")
		return "\n```" + lang + "\n" + unwrapCDATA(strings.TrimSpace(b)) + "\n```\n", consumed
	case "info", "note", "warning", "tip":
		label := strings.ToUpper(kind)
		if kind == "info" {
			label = "ℹ INFO"
		}
		b, lower := body("ac:rich-text-body", "ac:plain-text-body")
		var md string
		if depth >= 16 {
			md = strings.TrimSpace(DecodeHTMLEntities(storageStripTags(b)))
		} else {
			md = storageMarkdown(b, lower, depth+1)
		}
		lines := strings.Split(strings.TrimSuffix(md, "\n"), "\n")
		if md == "" {
			lines = nil
		}
		for i := range lines {
			if i < len(lines)-1 {
				lines[i] = strings.TrimSuffix(lines[i], "\r")
			}
			lines[i] = "> " + lines[i]
		}
		return "\n> **" + label + "**\n" + strings.Join(lines, "\n") + "\n", consumed
	case "status":
		label, ok := param("title")
		if !ok {
			label = name
		}
		return "[" + cases.Upper(language.Und).String(label) + "]", consumed
	}
	return "", consumed
}
func storageImage(src, lc string) (string, int) {
	end := len(src)
	self := strings.Index(lc, "/>")
	search := lc
	if self >= 0 {
		search = lc[:self]
	}
	close := strings.Index(search, "</ac:image>")
	if close >= 0 {
		end = close + 11
	} else if self >= 0 {
		end = self + 2
	}
	part, lower := src[:end], lc[:end]
	filename := "image"
	if start := strings.Index(lower, "<ri:attachment"); start >= 0 {
		tagEnd := start + 1
		if n := strings.IndexByte(lower[start:], '>'); n >= 0 {
			tagEnd = start + n + 1
		}
		inner := part[start+1 : max(tagEnd-1, start+1)]
		if strings.Contains(inner, `ri:filename="`) || strings.Contains(inner, `ri:filename='`) {
			filename = storageExtractAttr(inner, "ri:filename")
		}
	}
	return "![" + filename + "](" + filename + ")", end
}
func storageExtractAttr(s, name string) string {
	for _, q := range []string{`"`, `'`} {
		if i := strings.Index(s, name+"="+q); i >= 0 {
			rest := s[i+len(name)+2:]
			if j := strings.Index(rest, q); j >= 0 {
				return rest[:j]
			}
			return rest
		}
	}
	return ""
}
func storageStripTags(s string) string {
	var out strings.Builder
	for len(s) > 0 {
		if s[0] == '<' {
			if end := strings.IndexByte(s, '>'); end >= 0 {
				s = s[end+1:]
			} else {
				break
			}
		} else {
			end := strings.IndexByte(s, '<')
			if end < 0 {
				end = len(s)
			}
			out.WriteString(s[:end])
			s = s[end:]
		}
	}
	return out.String()
}
func DecodeHTMLEntities(s string) string {
	named := map[string]rune{"amp": '&', "lt": '<', "gt": '>', "quot": '"', "apos": '\'', "nbsp": ' ', "lsquo": '‘', "rsquo": '’', "ldquo": '“', "rdquo": '”', "ndash": '–', "mdash": '—', "hellip": '…', "bull": '•', "middot": '·', "larr": '←', "rarr": '→', "times": '×', "deg": '°', "copy": '©', "reg": '®', "trade": '™'}
	var out strings.Builder
	for {
		i := strings.IndexByte(s, '&')
		if i < 0 {
			out.WriteString(s)
			break
		}
		out.WriteString(s[:i])
		s = s[i+1:]
		semi := strings.IndexByte(s, ';')
		ok := false
		var r rune
		if semi >= 0 && semi <= 10 {
			name := s[:semi]
			r, ok = named[name]
			if strings.HasPrefix(name, "#") {
				num := name[1:]
				base := 10
				if strings.HasPrefix(num, "x") || strings.HasPrefix(num, "X") {
					base = 16
					num = num[1:]
				}
				v, err := strconv.ParseUint(num, base, 32)
				r = rune(v)
				ok = err == nil && utf8.ValidRune(r)
			}
		}
		if ok {
			out.WriteRune(r)
			s = s[semi+1:]
		} else {
			out.WriteByte('&')
		}
	}
	return out.String()
}
func unwrapCDATA(s string) string {
	var out strings.Builder
	for {
		i := strings.Index(s, "<![CDATA[")
		if i < 0 {
			out.WriteString(s)
			break
		}
		out.WriteString(s[:i])
		s = s[i+9:]
		if j := strings.Index(s, "]]>"); j >= 0 {
			out.WriteString(s[:j])
			s = s[j+3:]
		} else {
			out.WriteString(s)
			break
		}
	}
	return out.String()
}
func StorageLossyElements(storage string) []string {
	lc := asciiLower(storage)
	out := []string{}
	for _, tag := range []string{"ac:image", "ac:link", "ri:user", "ac:task-list", "ac:emoticon", "ac:inline-comment-marker"} {
		if strings.Contains(lc, "<"+tag) {
			out = append(out, tag)
		}
	}
	for p := 0; p < len(lc); {
		i := strings.Index(lc[p:], "<ac:structured-macro")
		if i < 0 {
			break
		}
		start := p + i
		end := len(lc)
		if i := strings.IndexByte(lc[start:], '>'); i >= 0 {
			end = start + i
		}
		name := asciiLower(storageExtractAttr(storage[start:end], "ac:name"))
		switch name {
		case "code", "info", "note", "warning", "tip", "status":
		default:
			label := name + " macro"
			if name == "" {
				label = "unnamed macro"
			}
			found := false
			for _, s := range out {
				found = found || s == label
			}
			if !found {
				out = append(out, label)
			}
		}
		p = min(end+1, len(lc))
	}
	return out
}
