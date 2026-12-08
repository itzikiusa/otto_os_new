package skillstatic

import (
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/itzikiusa/otto-plugin-skills-lab/internal/rustutf8"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

func isSpace(r rune) bool              { return unicode.IsSpace(r) }
func lower(s string) string            { return cases.Lower(language.Und).String(s) }
func readText(p string) (string, bool) { b, e := os.ReadFile(p); return rustutf8.Lossy(b), e == nil }
func exists(p string) bool             { _, e := os.Stat(p); return e == nil }

// join preserves Unix Rust PathBuf::push semantics. In particular, the OS
// resolves symlink/.. components; cleaning them here can select a different file.
func join(base string, parts ...string) string {
	for _, part := range parts {
		if strings.HasPrefix(part, "/") {
			base = part
		} else if base == "" || strings.HasSuffix(base, "/") {
			base += part
		} else {
			base += "/" + part
		}
	}
	return base
}

// Rust str::lines omits the final empty line and strips CR only before LF.
func lines(s string) []string {
	if s == "" {
		return nil
	}
	a := strings.Split(s, "\n")
	if a[len(a)-1] == "" {
		a = a[:len(a)-1]
	}
	for i := range a {
		if i < len(a)-1 || strings.HasSuffix(s, "\n") {
			a[i] = strings.TrimSuffix(a[i], "\r")
		}
	}
	return a
}
func lineCount(s string) int {
	if s == "" {
		return 0
	}
	return strings.Count(s, "\n") + 1
}
func wordCount(s string) int {
	return len(strings.FieldsFunc(s, func(r rune) bool {
		return !(unicode.IsLetter(r) || unicode.Is(unicode.Properties["Other_Alphabetic"], r) || unicode.IsNumber(r) || r == '_')
	}))
}
func hasAny(s string, terms ...string) bool {
	s = lower(s)
	for _, t := range terms {
		if strings.Contains(s, lower(t)) {
			return true
		}
	}
	return false
}
func listFiles(dir string, skipDots bool) []string {
	out := []string{}
	var walk func(string)
	walk = func(d string) {
		f, e := os.Open(d)
		if e != nil {
			return
		}
		entries, _ := f.ReadDir(-1)
		f.Close()
		for _, v := range entries {
			if skipDots && strings.HasPrefix(v.Name(), ".") {
				continue
			}
			p := join(d, v.Name())
			if v.IsDir() {
				walk(p)
			} else if v.Type().IsRegular() {
				out = append(out, p)
			}
		}
	}
	walk(dir)
	return out
}
func validName(s string) bool {
	ok := func(b byte) bool { return b >= 'a' && b <= 'z' || b >= '0' && b <= '9' }
	if len(s) == 0 || len(s) > 64 || strings.Contains(s, "--") || !ok(s[0]) || !ok(s[len(s)-1]) {
		return false
	}
	for i := range s {
		if !ok(s[i]) && s[i] != '-' {
			return false
		}
	}
	return true
}
func containsNear(text string, firsts, seconds []string, window int) bool {
	text = lower(text)
	for _, first := range firsts {
		from := 0
		for {
			pos := strings.Index(text[from:], first)
			if pos < 0 {
				break
			}
			start := from + pos
			tail := []rune(text[start+len(first):])
			if len(tail) > window {
				tail = tail[:window]
			}
			for _, s := range seconds {
				if strings.Contains(string(tail), s) {
					return true
				}
			}
			from = start + len(first)
		}
	}
	return false
}
func stripFences(s string) string {
	var out strings.Builder
	inside := false
	for _, l := range lines(s) {
		if strings.HasPrefix(strings.TrimLeftFunc(l, unicode.IsSpace), "```") {
			inside = !inside
			continue
		}
		if !inside {
			out.WriteString(l)
			out.WriteByte('\n')
		}
	}
	return out.String()
}
func placeholder(s string) bool {
	return strings.ContainsAny(s, "<>{}*$%") || strings.Contains(s, "...") || strings.Contains(s, "…") || strings.Contains(s, "path/to")
}
func asciiWord(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_'
}
func addUnique(out []string, s string) []string {
	for _, v := range out {
		if v == s {
			return out
		}
	}
	return append(out, s)
}
func citedReferences(s string) []string {
	out := []string{}
	from := 0
	for {
		pos := strings.Index(s[from:], "references/")
		if pos < 0 {
			break
		}
		start := from + pos
		boundary := start == 0 || !(asciiWord(s[start-1]) || s[start-1] == '-' || s[start-1] == '/')
		end := len(s)
		for i, c := range s[start:] {
			if unicode.IsSpace(c) || strings.ContainsRune("`\"')],", c) {
				end = start + i
				break
			}
		}
		raw := strings.TrimRight(s[start:end], ".:;")
		if boundary && len(raw) > len("references/") && !placeholder(raw) {
			out = addUnique(out, raw)
		}
		from = start + len("references/")
	}
	return out
}
func citedAbsPaths(s string) []string {
	out := []string{}
	for _, t := range strings.FieldsFunc(s, func(c rune) bool { return unicode.IsSpace(c) || strings.ContainsRune("`\"'()[],", c) }) {
		t = strings.TrimRight(t, ".:;!?")
		if !(strings.HasPrefix(t, "/") || strings.HasPrefix(t, "~/")) || len(t) < 6 || placeholder(t) || strings.Contains(t, "://") {
			continue
		}
		segs := strings.FieldsFunc(strings.TrimLeft(t, "~"), func(c rune) bool { return c == '/' })
		if len(segs) < 2 {
			continue
		}
		last := segs[len(segs)-1]
		i := strings.LastIndexByte(last, '.')
		if i < 0 {
			continue
		}
		ext := last[i+1:]
		if len(ext) < 1 || len(ext) > 5 {
			continue
		}
		ok := true
		for _, c := range ext {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
				ok = false
			}
		}
		if ok {
			out = addUnique(out, t)
		}
	}
	return out
}
func expandHome(s string) (string, bool) {
	if strings.HasPrefix(s, "~") {
		if s != "~" && !strings.HasPrefix(s, "~/") {
			return "", false
		}
		h, ok := os.LookupEnv("HOME")
		if !ok || !utf8.ValidString(h) {
			h, ok = os.LookupEnv("USERPROFILE")
		}
		if ok && utf8.ValidString(h) {
			if s == "~" {
				s = h
			} else {
				s = strings.TrimRight(h, "/") + "/" + s[2:]
			}
		}
	}
	return s, strings.HasPrefix(s, "/")
}
func unquote(s string) string { return strings.Trim(strings.Trim(strings.TrimSpace(s), "\""), "'") }
func parseFrontmatter(text string) (name, description *string, body string, ok bool) {
	if !strings.HasPrefix(text, "---") {
		return nil, nil, text, false
	}
	ls := lines(text)
	consumed := len(text)
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		consumed = i + 1
	}
	for _, l := range ls[1:] {
		ll := len(l) + 1
		if strings.TrimSpace(l) == "---" {
			i := consumed + ll
			body = ""
			if i <= len(text) && utf8.ValidString(text[i:]) {
				body = strings.TrimLeft(text[i:], "\n")
			}
			return name, description, body, true
		}
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "name:") && name == nil {
			n := unquote(strings.TrimSpace(t[len("name:"):]))
			name = &n
		} else if strings.HasPrefix(t, "description:") && description == nil {
			d := unquote(strings.TrimSpace(t[len("description:"):]))
			description = &d
		}
		consumed += ll
	}
	return name, description, text, false
}
func isHeading(l string) bool {
	t := strings.TrimLeftFunc(l, unicode.IsSpace)
	n := 0
	for n < len(t) && t[n] == '#' {
		n++
	}
	if n < 1 || n > 6 || n == len(t) {
		return false
	}
	c, _ := utf8.DecodeRuneInString(t[n:])
	return unicode.IsSpace(c) && len(strings.TrimSpace(t)) > n+1
}
func countWord(s, w string) int {
	if w == "" {
		return 0
	}
	return strings.Count(lower(s), lower(w))
}
func countWholeWord(s, w string) int {
	s, w = lower(s), lower(w)
	if w == "" {
		return 0
	}
	n, from := 0, 0
	for {
		p := strings.Index(s[from:], w)
		if p < 0 {
			break
		}
		start := from + p
		end := start + len(w)
		if (start == 0 || !asciiWord(s[start-1])) && (end >= len(s) || !asciiWord(s[end])) {
			n++
		}
		from = end
	}
	return n
}
func hasVersionMetadata(s string) bool {
	_, _, _, ok := parseFrontmatter(s)
	if !ok {
		return false
	}
	a := strings.Split(s, "---")
	for _, l := range lines(a[1]) {
		if strings.HasPrefix(strings.TrimLeftFunc(l, unicode.IsSpace), "version:") {
			return true
		}
	}
	return false
}

func fileName(p string) string {
	parts := strings.Split(p, "/")
	for len(parts) > 0 && (parts[len(parts)-1] == "" || parts[len(parts)-1] == ".") {
		parts = parts[:len(parts)-1]
	}
	if len(parts) == 0 || parts[len(parts)-1] == ".." {
		return ""
	}
	return parts[len(parts)-1]
}
func extension(p string) string {
	n := fileName(p)
	i := strings.LastIndexByte(n, '.')
	if i <= 0 {
		return ""
	}
	return n[i+1:]
}
