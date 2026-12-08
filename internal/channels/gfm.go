// Package channels contains concrete channel transport primitives. Constructing
// an adapter does not start a listener, read a profile or send a message.
package channels

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

type dialect uint8

const (
	slackDialect dialect = iota
	telegramDialect
)

type style uint8

const (
	boldStyle style = iota
	italicStyle
	strikeStyle
)

func htmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}
func (d dialect) esc(s string) string {
	if d == slackDialect {
		return s
	}
	return htmlEscape(s)
}
func (d dialect) wrap(s style, inner string) string {
	if d == slackDialect {
		token := "*"
		if s == italicStyle {
			token = "_"
		}
		if s == strikeStyle {
			token = "~"
		}
		return token + inner + token
	}
	tag := "b"
	if s == italicStyle {
		tag = "i"
	}
	if s == strikeStyle {
		tag = "s"
	}
	return "<" + tag + ">" + inner + "</" + tag + ">"
}
func (d dialect) code(s string) string {
	if d == slackDialect {
		return "`" + s + "`"
	}
	return "<code>" + htmlEscape(s) + "</code>"
}
func (d dialect) block(lines []string) string {
	s := strings.Join(lines, "\n")
	if d == slackDialect {
		return "```\n" + s + "\n```"
	}
	return "<pre>" + htmlEscape(s) + "</pre>"
}
func (d dialect) link(url string, label []rune) string {
	if d == slackDialect {
		var b strings.Builder
		for _, c := range label {
			if !strings.ContainsRune("*`|<>", c) {
				b.WriteRune(c)
			}
		}
		s := b.String()
		if strings.TrimSpace(s) == "" || s == url {
			return "<" + url + ">"
		}
		return "<" + url + "|" + s + ">"
	}
	return `<a href="` + strings.ReplaceAll(htmlEscape(url), `"`, "&quot;") + `">` + inlineGFM(d, label) + "</a>"
}
func ToSlackMrkdwn(s string) string  { return convertGFM(slackDialect, s) }
func ToTelegramHTML(s string) string { return convertGFM(telegramDialect, s) }

// Rust str::lines consumes LF and CRLF terminators, keeps a lone CR and omits
// the final empty item. It does not split Unicode line-separator characters.
func gfmLines(s string) []string {
	out := []string{}
	for len(s) > 0 {
		i := strings.IndexByte(s, '\n')
		if i < 0 {
			out = append(out, s)
			break
		}
		out = append(out, strings.TrimSuffix(s[:i], "\r"))
		s = s[i+1:]
	}
	return out
}
func convertGFM(d dialect, md string) string {
	lines := gfmLines(md)
	out := make([]string, 0, len(lines))
	for i := 0; i < len(lines); {
		t := strings.TrimLeftFunc(lines[i], unicode.IsSpace)
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			fence := t[:3]
			body := []string{}
			i++
			for i < len(lines) && !strings.HasPrefix(strings.TrimLeftFunc(lines[i], unicode.IsSpace), fence) {
				body = append(body, lines[i])
				i++
			}
			i++
			out = append(out, d.block(body))
			continue
		}
		if strings.ContainsRune(t, '|') && i+1 < len(lines) && isTableSep(strings.TrimSpace(lines[i+1])) {
			rows := []string{}
			for i < len(lines) && strings.ContainsRune(lines[i], '|') && strings.TrimSpace(lines[i]) != "" {
				rows = append(rows, lines[i])
				i++
			}
			out = append(out, d.block(renderTable(rows)))
			continue
		}
		out = append(out, convertGFMLine(d, lines[i]))
		i++
	}
	return strings.Join(out, "\n")
}
func isTableSep(t string) bool {
	if !strings.ContainsRune(t, '|') || !strings.ContainsRune(t, '-') {
		return false
	}
	for _, c := range t {
		if !strings.ContainsRune("|-: \t", c) {
			return false
		}
	}
	return true
}
func renderTable(rows []string) []string {
	cells := make([][]string, 0, len(rows))
	cols := 0
	for _, r := range rows {
		t := strings.TrimSpace(r)
		if isTableSep(t) {
			cells = append(cells, nil)
			continue
		}
		t = strings.TrimPrefix(t, "|")
		t = strings.TrimSuffix(t, "|")
		row := strings.Split(t, "|")
		for i, c := range row {
			row[i] = strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(c), "**", ""), "`", "")
		}
		cells = append(cells, row)
		cols = max(cols, len(row))
	}
	widths := make([]int, cols)
	for _, row := range cells {
		for i, c := range row {
			widths[i] = max(widths[i], utf8.RuneCountInString(c))
		}
	}
	out := []string{}
	for _, row := range cells {
		parts := make([]string, cols)
		if row == nil {
			for i, w := range widths {
				parts[i] = strings.Repeat("-", w)
			}
			out = append(out, strings.Join(parts, "-+-"))
			continue
		}
		for i := 0; i < cols; i++ {
			c := ""
			if i < len(row) {
				c = row[i]
			}
			parts[i] = c + strings.Repeat(" ", max(0, widths[i]-utf8.RuneCountInString(c)))
		}
		out = append(out, strings.TrimRightFunc(strings.Join(parts, " | "), unicode.IsSpace))
	}
	return out
}
func convertGFMLine(d dialect, line string) string {
	t := strings.TrimLeftFunc(line, unicode.IsSpace)
	indent := line[:len(line)-len(t)]
	hashes := 0
	for hashes < len(t) && t[hashes] == '#' {
		hashes++
	}
	if hashes >= 1 && hashes <= 6 && (len(t) == hashes || t[hashes] == ' ') {
		text := strings.ReplaceAll(strings.TrimSpace(strings.TrimRight(strings.TrimSpace(t[hashes:]), "#")), "**", "")
		if text == "" {
			return ""
		}
		return d.wrap(boldStyle, inlineGFM(d, []rune(text)))
	}
	var b strings.Builder
	for _, c := range t {
		if !unicode.IsSpace(c) {
			b.WriteRune(c)
		}
	}
	compact := b.String()
	if len(compact) >= 3 && (strings.Trim(compact, "-") == "" || strings.Trim(compact, "*") == "" || strings.Trim(compact, "_") == "") {
		return "──────────"
	}
	for _, marker := range []string{"- ", "* ", "+ "} {
		if rest, ok := strings.CutPrefix(t, marker); ok {
			return indent + "• " + inlineGFM(d, []rune(rest))
		}
	}
	return inlineGFM(d, []rune(line))
}
func inlineGFM(d dialect, s []rune) string {
	var out strings.Builder
	for i := 0; i < len(s); {
		c := s[i]
		if c == '`' {
			run := runeRun(s, i, '`')
			if end := findBacktickClose(s, i+run, run); end >= 0 {
				out.WriteString(d.code(strings.TrimSpace(string(s[i+run : end]))))
				i = end + run
			} else {
				out.WriteString(strings.Repeat("`", run))
				i += run
			}
			continue
		}
		if c == '[' || c == '!' && i+1 < len(s) && s[i+1] == '[' {
			start := i
			if c == '!' {
				start++
			}
			if label, url, next, ok := parseGFMLink(s, start); ok {
				out.WriteString(d.link(url, label))
				i = next
				continue
			}
		}
		if st, delim, ok := gfmDelim(s, i); ok {
			if end := findGFMClose(s, i, delim); end >= 0 {
				out.WriteString(d.wrap(st, inlineGFM(d, s[i+len(delim):end])))
				i = end + len(delim)
				continue
			}
			out.WriteString(d.esc(string(delim)))
			i += len(delim)
			continue
		}
		out.WriteString(d.esc(string(c)))
		i++
	}
	return out.String()
}
func runeRun(s []rune, from int, c rune) int {
	n := 0
	for from+n < len(s) && s[from+n] == c {
		n++
	}
	return n
}
func runePrefix(s, p []rune) bool {
	if len(s) < len(p) {
		return false
	}
	for i, c := range p {
		if s[i] != c {
			return false
		}
	}
	return true
}
func gfmDelim(s []rune, i int) (style, []rune, bool) {
	rest := s[i:]
	if runePrefix(rest, []rune("**")) {
		return boldStyle, []rune("**"), true
	}
	if runePrefix(rest, []rune("~~")) {
		return strikeStyle, []rune("~~"), true
	}
	if rest[0] == '*' {
		return boldStyle, []rune("*"), true
	}
	if rest[0] == '_' {
		return italicStyle, []rune("_"), true
	}
	return 0, nil, false
}

// Rust char::is_alphanumeric is Alphabetic OR Number (not just decimal digits).
// Both pinned toolchain source tables advertise Unicode17; exhaustive differential
// scalar-value validation is not claimed by the source-vector tests.
func gfmAlphanumeric(c rune) bool {
	return unicode.IsLetter(c) || unicode.IsNumber(c) || unicode.Is(unicode.Other_Alphabetic, c)
}
func findGFMClose(s []rune, i int, delim []rune) int {
	open := i + len(delim)
	if open >= len(s) || unicode.IsSpace(s[open]) {
		return -1
	}
	under := string(delim) == "_"
	if under && i > 0 && gfmAlphanumeric(s[i-1]) {
		return -1
	}
	for j := open + 1; j+len(delim) <= len(s); {
		if s[j] == '`' {
			run := runeRun(s, j, '`')
			if end := findBacktickClose(s, j+run, run); end >= 0 {
				j = end + run
				continue
			}
		}
		if runePrefix(s[j:], delim) && !unicode.IsSpace(s[j-1]) && !(string(delim) == "*" && (j+1 < len(s) && s[j+1] == '*' || s[j-1] == '*')) && !(under && j+1 < len(s) && gfmAlphanumeric(s[j+1])) {
			return j
		}
		j++
	}
	return -1
}
func findBacktickClose(s []rune, from, run int) int {
	for j := from; j < len(s); {
		if s[j] == '`' {
			n := runeRun(s, j, '`')
			if n == run {
				return j
			}
			j += n
		} else {
			j++
		}
	}
	return -1
}
func parseGFMLink(s []rune, start int) ([]rune, string, int, bool) {
	depth, close := 0, -1
	for k := start; k < len(s); k++ {
		switch s[k] {
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				close = k
			}
		}
		if close >= 0 {
			break
		}
	}
	if close < 0 || close+1 >= len(s) || s[close+1] != '(' {
		return nil, "", 0, false
	}
	depth, end := 0, -1
	for k := close + 1; k < len(s); k++ {
		switch s[k] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				end = k
			}
		}
		if end >= 0 {
			break
		}
	}
	if end < 0 {
		return nil, "", 0, false
	}
	targets := strings.Fields(string(s[close+2 : end]))
	if len(targets) == 0 {
		return nil, "", 0, false
	}
	url := strings.TrimRight(strings.TrimLeft(targets[0], "<"), ">")
	if url == "" {
		return nil, "", 0, false
	}
	return s[start+1 : close], url, end + 1, true
}
