package issues

import (
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// This is the source's bounded custom Markdown tree, shared by both emitters.
// It deliberately is not a general CommonMark parser.
type mdBlock struct {
	kind       string
	level      int
	text, lang string
	lines      []string
	children   []mdBlock
	list       *mdList
	rows       [][]string
}
type mdList struct {
	ordered bool
	start   uint64
	items   []mdItem
}
type mdItem struct {
	task   *bool
	blocks []mdBlock
}
type mdMark struct {
	kind int
	href string
}

const (
	mdStrong = iota
	mdEm
	mdStrike
	mdCode
	mdLink
)

type mdInline struct {
	text  string
	marks []mdMark
	br    bool
}

const mdDepthMax = 32

func normalizeMarkdown(md string) []string {
	md = strings.ReplaceAll(strings.ReplaceAll(md, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(md, "\n")
	for i, l := range lines {
		n := len(l) - len(strings.TrimLeft(l, " \t"))
		head := strings.ReplaceAll(l[:n], "\t", "    ")
		rest := strings.Map(func(c rune) rune {
			if unicode.IsControl(c) && c != '\t' {
				return -1
			}
			return c
		}, l[n:])
		lines[i] = head + rest
	}
	return lines
}
func mdIndent(s string) int { return len(s) - len(strings.TrimLeft(s, " ")) }
func mdBlank(s string) bool { return strings.TrimSpace(s) == "" }
func asciiLower(s string) string {
	return strings.Map(func(c rune) rune {
		if c >= 'A' && c <= 'Z' {
			return c + 32
		}
		return c
	}, s)
}
func fenceOpen(line string) (string, string, bool) {
	if mdIndent(line) > 3 {
		return "", "", false
	}
	t := strings.TrimLeftFunc(line, unicode.IsSpace)
	if t == "" || (t[0] != '`' && t[0] != '~') {
		return "", "", false
	}
	run := 0
	for run < len(t) && t[run] == t[0] {
		run++
	}
	if run < 3 {
		return "", "", false
	}
	info := strings.TrimSpace(t[run:])
	if t[0] == '`' && strings.Contains(info, "`") {
		return "", "", false
	}
	lang := ""
	if fields := strings.Fields(info); len(fields) > 0 {
		lang = fields[0]
	}
	return t[:run], lang, true
}
func mdHeading(line string) (int, string, bool) {
	if mdIndent(line) > 3 {
		return 0, "", false
	}
	t := strings.TrimSpace(line)
	n := 0
	for n < len(t) && t[n] == '#' {
		n++
	}
	if n < 1 || n > 6 {
		return 0, "", false
	}
	rest := t[n:]
	if rest != "" && !strings.HasPrefix(rest, " ") {
		return 0, "", false
	}
	rest = strings.TrimSpace(rest)
	trimmed := strings.TrimRight(rest, "#")
	if trimmed == "" || strings.HasSuffix(trimmed, " ") {
		rest = strings.TrimRightFunc(trimmed, unicode.IsSpace)
	}
	return n, rest, true
}
func mdRule(line string) bool {
	if mdIndent(line) > 3 {
		return false
	}
	s := strings.Map(func(c rune) rune {
		if unicode.IsSpace(c) {
			return -1
		}
		return c
	}, line)
	if len(s) < 3 {
		return false
	}
	for _, c := range []byte{'-', '*', '_'} {
		if strings.Trim(s, string(c)) == "" {
			return true
		}
	}
	return false
}

type mdMarker struct {
	ordered    bool
	start      uint64
	contentCol int
}

func listMarker(line string) (mdMarker, bool) {
	ind := mdIndent(line)
	rest := line[ind:]
	m := mdMarker{start: 1}
	mlen := 1
	if rest == "" {
		return m, false
	}
	if !strings.ContainsRune("-*+", rune(rest[0])) {
		digits := 0
		for digits < len(rest) && rest[digits] >= '0' && rest[digits] <= '9' {
			digits++
		}
		if digits == 0 || digits > 9 || digits == len(rest) || (rest[digits] != '.' && rest[digits] != ')') {
			return m, false
		}
		m.ordered = true
		m.start, _ = strconv.ParseUint(rest[:digits], 10, 64)
		mlen = digits + 1
	}
	after := rest[mlen:]
	if after != "" && !strings.HasPrefix(after, " ") {
		return m, false
	}
	spaces := len(after) - len(strings.TrimLeft(after, " "))
	pad := spaces
	if mdBlank(after) || spaces > 4 {
		pad = 1
	}
	m.contentCol = ind + mlen + pad
	return m, true
}
func splitMDCells(line string) []string {
	t := strings.TrimPrefix(strings.TrimSpace(line), "|")
	if strings.HasSuffix(t, "|") && !strings.HasSuffix(t, "\\|") {
		t = t[:len(t)-1]
	}
	cells := []string{}
	var cur strings.Builder
	c := []rune(t)
	for i := 0; i < len(c); i++ {
		if c[i] == '\\' && i+1 < len(c) && c[i+1] == '|' {
			cur.WriteRune('|')
			i++
		} else if c[i] == '|' {
			cells = append(cells, strings.TrimSpace(cur.String()))
			cur.Reset()
		} else {
			cur.WriteRune(c[i])
		}
	}
	return append(cells, strings.TrimSpace(cur.String()))
}
func mdTableDelimiter(line string) bool {
	if !strings.Contains(line, "|") || !strings.Contains(line, "-") {
		return false
	}
	for _, c := range splitMDCells(line) {
		s := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(c), ":"), ":")
		if s == "" || strings.Trim(s, "-") != "" {
			return false
		}
	}
	return true
}
func mdTableStart(lines []string, i int) bool {
	return i+1 < len(lines) && strings.Contains(lines[i], "|") && mdTableDelimiter(lines[i+1])
}
func startsMDBlock(lines []string, i int) bool {
	l := lines[i]
	_, _, f := fenceOpen(l)
	_, _, h := mdHeading(l)
	_, m := listMarker(l)
	return f || h || mdRule(l) || (mdIndent(l) <= 3 && strings.HasPrefix(strings.TrimLeftFunc(l, unicode.IsSpace), ">")) || m || mdTableStart(lines, i)
}
func mdCallout(first string) (string, string, bool) {
	t := strings.TrimSpace(first)
	close := strings.IndexByte(t, ']')
	if !strings.HasPrefix(t, "[!") || close < 2 {
		return "", "", false
	}
	kind := strings.ToUpper(t[2:close])
	switch kind {
	case "NOTE", "INFO", "IMPORTANT", "TIP", "SUCCESS", "WARNING", "CAUTION", "DANGER", "ERROR":
		return kind, strings.TrimSpace(t[close+1:]), true
	}
	return "", "", false
}
func parseMDBlocks(lines []string, depth int) []mdBlock {
	out := []mdBlock{}
	if depth > mdDepthMax {
		v := []string{}
		for _, l := range lines {
			if t := strings.TrimSpace(l); t != "" {
				v = append(v, t)
			}
		}
		if len(v) > 0 {
			out = append(out, mdBlock{kind: "para", lines: v})
		}
		return out
	}
	for i := 0; i < len(lines); {
		line := lines[i]
		if mdBlank(line) {
			i++
			continue
		}
		if fence, lang, ok := fenceOpen(line); ok {
			strip := mdIndent(line)
			ch := fence[0]
			body := []string{}
			i++
			for i < len(lines) {
				t := strings.TrimLeftFunc(lines[i], unicode.IsSpace)
				run := 0
				for run < len(t) && t[run] == ch {
					run++
				}
				if run >= len(fence) && mdBlank(t[run:]) {
					i++
					break
				}
				cut := min(mdIndent(lines[i]), strip)
				body = append(body, lines[i][cut:])
				i++
			}
			out = append(out, mdBlock{kind: "code", lang: lang, text: strings.Join(body, "\n")})
			continue
		}
		if level, text, ok := mdHeading(line); ok {
			out = append(out, mdBlock{kind: "heading", level: level, text: text})
			i++
			continue
		}
		if mdRule(line) {
			out = append(out, mdBlock{kind: "rule"})
			i++
			continue
		}
		if mdTableStart(lines, i) {
			rows := [][]string{splitMDCells(line)}
			i += 2
			for i < len(lines) && !mdBlank(lines[i]) && strings.Contains(lines[i], "|") {
				rows = append(rows, splitMDCells(lines[i]))
				i++
			}
			width := 1
			for _, r := range rows {
				width = max(width, len(r))
			}
			for j := range rows {
				for len(rows[j]) < width {
					rows[j] = append(rows[j], "")
				}
			}
			out = append(out, mdBlock{kind: "table", rows: rows})
			continue
		}
		if mdIndent(line) <= 3 && strings.HasPrefix(strings.TrimLeftFunc(line, unicode.IsSpace), ">") {
			inner := []string{}
			for i < len(lines) && strings.HasPrefix(strings.TrimLeftFunc(lines[i], unicode.IsSpace), ">") {
				t := strings.TrimLeftFunc(lines[i], unicode.IsSpace)[1:]
				inner = append(inner, strings.TrimPrefix(t, " "))
				i++
			}
			if panel, rest, ok := mdCallout(inner[0]); ok {
				body := append([]string{rest}, inner[1:]...)
				out = append(out, mdBlock{kind: "panel", text: panel, children: parseMDBlocks(body, depth+1)})
			} else {
				out = append(out, mdBlock{kind: "quote", children: parseMDBlocks(inner, depth+1)})
			}
			continue
		}
		if _, ok := listMarker(line); ok {
			list, next := parseMDList(lines, i, depth)
			out = append(out, mdBlock{kind: "list", list: &list})
			i = next
			continue
		}
		para := []string{strings.TrimSpace(line)}
		i++
		for i < len(lines) && !mdBlank(lines[i]) {
			t := strings.TrimSpace(lines[i])
			level := 0
			if t != "" && strings.Trim(t, "=") == "" {
				level = 1
			} else if len(t) >= 2 && strings.Trim(t, "-") == "" {
				level = 2
			}
			if level != 0 {
				out = append(out, mdBlock{kind: "heading", level: level, text: strings.Join(para, " ")})
				para = nil
				i++
				break
			}
			if startsMDBlock(lines, i) {
				break
			}
			para = append(para, t)
			i++
		}
		if len(para) > 0 {
			out = append(out, mdBlock{kind: "para", lines: para})
		}
	}
	return out
}
func taskMarker(head string) (*bool, string) {
	t := strings.TrimLeftFunc(head, unicode.IsSpace)
	for _, m := range []struct {
		prefix string
		done   bool
	}{{"[ ]", false}, {"[x]", true}, {"[X]", true}} {
		if strings.HasPrefix(t, m.prefix) {
			rest := strings.TrimPrefix(t, m.prefix)
			if rest == "" || strings.HasPrefix(rest, " ") {
				v := m.done
				return &v, strings.TrimLeftFunc(rest, unicode.IsSpace)
			}
		}
	}
	return nil, ""
}
func parseMDList(lines []string, start, depth int) (mdList, int) {
	first, _ := listMarker(lines[start])
	base := mdIndent(lines[start])
	list := mdList{ordered: first.ordered, start: first.start, items: []mdItem{}}
	i := start
	for i < len(lines) {
		m, ok := listMarker(lines[i])
		if !ok {
			break
		}
		ind := mdIndent(lines[i])
		if m.ordered != list.ordered || ind > base+1 || ind+1 < base {
			break
		}
		head := ""
		if m.contentCol <= len(lines[i]) {
			head = lines[i][m.contentCol:]
		}
		body := []string{head}
		j := i + 1
		for j < len(lines) {
			l := lines[j]
			if mdBlank(l) {
				k := j
				for k < len(lines) && mdBlank(lines[k]) {
					k++
				}
				if k < len(lines) && mdIndent(lines[k]) > base {
					for n := j; n < k; n++ {
						body = append(body, "")
					}
					j = k
					continue
				}
				break
			}
			indJ := mdIndent(l)
			if indJ > base {
				body = append(body, l[min(indJ, m.contentCol):])
			} else if !startsMDBlock(lines, j) && len(body) > 0 && !mdBlank(body[len(body)-1]) {
				body = append(body, strings.TrimSpace(l))
			} else {
				break
			}
			j++
		}
		task, rest := taskMarker(body[0])
		if task != nil {
			body[0] = rest
		}
		list.items = append(list.items, mdItem{task: task, blocks: parseMDBlocks(body, depth+1)})
		k := j
		for k < len(lines) && mdBlank(lines[k]) {
			k++
		}
		if k < len(lines) && mdIndent(lines[k]) <= base+1 {
			if _, ok := listMarker(lines[k]); ok {
				i = k
				continue
			}
		}
		i = j
		break
	}
	return list, max(i, start+1)
}
func withMDMarks(marks, add []mdMark) []mdMark {
	m := append([]mdMark{}, marks...)
	for _, a := range add {
		if a.kind == mdLink {
			next := m[:0]
			for _, x := range m {
				if x.kind != mdLink {
					next = append(next, x)
				}
			}
			m = next
		}
		exists := false
		for _, x := range m {
			if x == a {
				exists = true
				break
			}
		}
		if !exists {
			m = append(m, a)
		}
	}
	sort.Slice(m, func(i, j int) bool {
		if m[i].kind == m[j].kind {
			return m[i].href < m[j].href
		}
		return m[i].kind < m[j].kind
	})
	return m
}
func mdHasMark(m []mdMark, kind int) bool {
	for _, v := range m {
		if v.kind == kind {
			return true
		}
	}
	return false
}
func mdCodeSpan(c []rune, i int) (int, int, bool) {
	run := 0
	for i+run < len(c) && c[i+run] == '`' {
		run++
	}
	for j := i + run; j < len(c); {
		if c[j] == '`' {
			r := 0
			for j+r < len(c) && c[j+r] == '`' {
				r++
			}
			if r == run {
				return j, run, true
			}
			j += r
		} else {
			j++
		}
	}
	return 0, 0, false
}
func mdMatching(c []rune, i int, open, close rune) (int, bool) {
	depth := 0
	for j := i; j < len(c); j++ {
		switch c[j] {
		case '\\':
			j++
		case '`':
			if end, run, ok := mdCodeSpan(c, j); ok {
				j = end + run - 1
			}
		default:
			if c[j] == open {
				depth++
			} else if c[j] == close {
				depth--
				if depth == 0 {
					return j, true
				}
			}
		}
	}
	return 0, false
}

type mdMemoKey struct {
	from, size int
	ch         rune
}

func mdCloser(c []rune, from int, ch rune, size int, memo map[mdMemoKey]int, depth int) int {
	key := mdMemoKey{from, size, ch}
	if n, ok := memo[key]; ok {
		return n
	}
	found := -1
	for j := from; j < len(c); {
		switch {
		case c[j] == '\\':
			j += 2
		case c[j] == '`':
			if end, run, ok := mdCodeSpan(c, j); ok {
				j = end + run
			} else {
				j++
			}
		case c[j] == ch:
			r := 0
			for j+r < len(c) && c[j+r] == ch {
				r++
			}
			next := j + r
			closes := j > from && !unicode.IsSpace(c[j-1]) && (ch != '_' || next == len(c) || !mdAlphanumeric(c[next]))
			if closes && r >= size {
				found = j
				j = len(c)
				continue
			}
			if depth < 8 && next < len(c) && !unicode.IsSpace(c[next]) {
				if e := mdCloser(c, next, ch, r, memo, depth+1); e >= 0 {
					j = e + r
					continue
				}
			}
			j += r
		default:
			j++
		}
	}
	memo[key] = found
	return found
}
func mdAlphanumeric(c rune) bool {
	return unicode.IsLetter(c) || unicode.IsNumber(c) || unicode.Is(unicode.Properties["Other_Alphabetic"], c)
}
func mdLinkAt(c []rune, i int) ([]rune, string, int, bool) {
	close, ok := mdMatching(c, i, '[', ']')
	if !ok || close+1 >= len(c) || c[close+1] != '(' {
		return nil, "", 0, false
	}
	end, ok := mdMatching(c, close+1, '(', ')')
	if !ok {
		return nil, "", 0, false
	}
	raw := strings.TrimSpace(string(c[close+2 : end]))
	if p := strings.IndexAny(raw, " \t"); p >= 0 {
		raw = raw[:p]
	}
	dest := strings.TrimRight(strings.TrimLeft(raw, "<"), ">")
	return c[i+1 : close], dest, end, true
}
func mdBareURLLen(c []rune, i int) int {
	rest := string(c[i:min(len(c), i+8)])
	if !strings.HasPrefix(rest, "http://") && !strings.HasPrefix(rest, "https://") {
		return 0
	}
	if i > 0 && (mdAlphanumeric(c[i-1]) || c[i-1] == '/') {
		return 0
	}
	n := 0
	for i+n < len(c) && !unicode.IsSpace(c[i+n]) && c[i+n] != '<' {
		n++
	}
	for n > 0 {
		last := c[i+n-1]
		s := string(c[i : i+n])
		unbalanced := last == ')' && strings.Count(s, ")") > strings.Count(s, "(")
		if strings.ContainsRune(".,;:!?\"'", last) || unbalanced {
			n--
		} else {
			break
		}
	}
	if n > 7 {
		return n
	}
	return 0
}
func parseMDInline(c []rune, marks []mdMark, out *[]mdInline, depth int) {
	if depth > mdDepthMax {
		*out = append(*out, mdInline{text: string(c), marks: append([]mdMark{}, marks...)})
		return
	}
	memo := map[mdMemoKey]int{}
	var buf strings.Builder
	flush := func() {
		if buf.Len() > 0 {
			*out = append(*out, mdInline{text: buf.String(), marks: append([]mdMark{}, marks...)})
			buf.Reset()
		}
	}
	for i := 0; i < len(c); {
		ch := c[i]
		if ch == '\\' && i+1 < len(c) && c[i+1] < 128 && strings.ContainsRune("!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~", c[i+1]) {
			buf.WriteRune(c[i+1])
			i += 2
			continue
		}
		if ch == '`' {
			if end, run, ok := mdCodeSpan(c, i); ok {
				code := strings.ReplaceAll(string(c[i+run:end]), "\n", " ")
				if len(code) > 2 && strings.HasPrefix(code, " ") && strings.HasSuffix(code, " ") {
					code = code[1 : len(code)-1]
				}
				flush()
				m := []mdMark{{kind: mdCode}}
				for _, x := range marks {
					if x.kind == mdLink {
						m = append(m, x)
					}
				}
				*out = append(*out, mdInline{text: code, marks: m})
				i = end + run
				continue
			}
			run := 0
			for i+run < len(c) && c[i+run] == '`' {
				run++
			}
			buf.WriteString(string(c[i : i+run]))
			i += run
			continue
		}
		if ch == '<' {
			end := i
			for end < len(c) && c[end] != '>' {
				end++
			}
			if end < len(c) {
				tag := string(c[i+1 : end])
				t := asciiLower(strings.TrimSpace(strings.TrimRight(strings.TrimSpace(tag), "/")))
				if t == "br" {
					flush()
					*out = append(*out, mdInline{br: true})
					i = end + 1
					continue
				}
				isURL := strings.HasPrefix(tag, "http://") || strings.HasPrefix(tag, "https://") || strings.HasPrefix(tag, "mailto:")
				if isURL && strings.IndexFunc(tag, unicode.IsSpace) < 0 {
					flush()
					*out = append(*out, mdInline{text: tag, marks: withMDMarks(marks, []mdMark{{kind: mdLink, href: tag}})})
					i = end + 1
					continue
				}
			}
		}
		if ch == '[' || (ch == '!' && i+1 < len(c) && c[i+1] == '[') {
			at := i
			if ch == '!' {
				at++
			}
			if text, dest, end, ok := mdLinkAt(c, at); ok {
				flush()
				if len(text) == 0 {
					text = []rune(dest)
				}
				m := marks
				if dest != "" {
					m = withMDMarks(marks, []mdMark{{kind: mdLink, href: dest}})
				}
				parseMDInline(text, m, out, depth+1)
				i = end + 1
				continue
			}
		}
		if ch == '*' || ch == '_' || ch == '~' {
			run := 0
			for i+run < len(c) && c[i+run] == ch {
				run++
			}
			opens := i+run < len(c) && !unicode.IsSpace(c[i+run]) && (ch != '_' || i == 0 || !mdAlphanumeric(c[i-1]))
			sizes := []int{}
			if ch == '~' {
				if run == 2 {
					sizes = []int{2}
				}
			} else {
				switch run {
				case 1:
					sizes = []int{1}
				case 2:
					sizes = []int{2, 1}
				default:
					sizes = []int{3, 2, 1}
				}
			}
			size, end := 0, -1
			if opens {
				for _, s := range sizes {
					if e := mdCloser(c, i+run, ch, s, memo, 0); e >= 0 {
						size, end = s, e
						break
					}
				}
			}
			if end >= 0 {
				buf.WriteString(string(c[i : i+run-size]))
				flush()
				add := []mdMark{}
				if ch == '~' {
					add = []mdMark{{kind: mdStrike}}
				} else {
					switch size {
					case 1:
						add = []mdMark{{kind: mdEm}}
					case 2:
						add = []mdMark{{kind: mdStrong}}
					default:
						add = []mdMark{{kind: mdStrong}, {kind: mdEm}}
					}
				}
				parseMDInline(c[i+run:end], withMDMarks(marks, add), out, depth+1)
				i = end + size
				continue
			}
			buf.WriteString(string(c[i : i+run]))
			i += run
			continue
		}
		if !mdHasMark(marks, mdLink) {
			if n := mdBareURLLen(c, i); n > 0 {
				flush()
				url := string(c[i : i+n])
				*out = append(*out, mdInline{text: url, marks: withMDMarks(marks, []mdMark{{kind: mdLink, href: url}})})
				i += n
				continue
			}
		}
		buf.WriteRune(ch)
		i++
	}
	flush()
}
func mdInlines(s string) []mdInline {
	out := []mdInline{}
	parseMDInline([]rune(s), nil, &out, 0)
	return out
}
func mdParaSpans(lines []string) []mdInline {
	out := []mdInline{}
	for i, l := range lines {
		if i > 0 {
			out = append(out, mdInline{br: true})
		}
		l = strings.TrimRightFunc(l, unicode.IsSpace)
		l = strings.TrimSuffix(l, "\\")
		out = append(out, mdInlines(strings.TrimLeftFunc(l, unicode.IsSpace))...)
	}
	return out
}
