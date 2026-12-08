// Package names preserves the source ordered session-name catalog, allocator,
// and leading-address resolver. Used sets contain already-lowercased titles.
package names

import (
	"embed"
	"fmt"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"strings"
	"sync"
	"unicode"
)

const DefaultTheme = "footballers"
const ThemeNone = "none"

type Allocated struct{ Title, Handle, Full string }
type Addressable struct{ ID, Handle, Title, Full string }
type Addressed struct {
	Targets   []string
	Text      string
	Broadcast bool
}
type ThemeInfo struct {
	ID       string   `json:"id"`
	Label    string   `json:"label"`
	Capacity int      `json:"capacity"`
	Sample   []string `json:"sample"`
}
type headEntry struct{ handle, full string }
type builtinTheme struct {
	id, label     string
	head          []headEntry
	firsts, lasts []string
}

//go:embed data/*.txt
var data embed.FS
var once sync.Once
var themes []builtinTheme

func Lower(s string) string { return cases.Lower(language.Und).String(s) }
func parseThemeFile(text string) builtinTheme {
	t := builtinTheme{}
	sec := ""
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if name, ok := strings.CutPrefix(line, "## "); ok {
			sec = strings.Map(func(r rune) rune {
				if r >= 'a' && r <= 'z' {
					return r - 32
				}
				return r
			}, strings.TrimSpace(name))
			continue
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		switch sec {
		case "HEAD":
			if h, f, ok := strings.Cut(line, "|"); ok {
				h, f = strings.TrimSpace(h), strings.TrimSpace(f)
				if h != "" && f != "" {
					t.head = append(t.head, headEntry{h, f})
				}
			}
		case "FIRST":
			t.firsts = append(t.firsts, line)
		case "LAST":
			t.lasts = append(t.lasts, line)
		}
	}
	return t
}
func builtins() []builtinTheme {
	once.Do(func() {
		for _, x := range [][2]string{{"footballers", "Footballers"}, {"basketball", "Basketball Stars"}, {"movie_stars", "Movie Stars"}, {"scientists", "Scientists"}, {"musicians", "Musicians"}, {"authors", "Authors"}, {"painters", "Painters"}, {"f1_drivers", "F1 Drivers"}} {
			raw, e := data.ReadFile("data/" + x[0] + ".txt")
			if e != nil {
				panic(e)
			}
			t := parseThemeFile(string(raw))
			t.id, t.label = x[0], x[1]
			themes = append(themes, t)
		}
	})
	return themes
}
func findBuiltin(id string) *builtinTheme {
	for i := range builtins() {
		if themes[i].id == id {
			return &themes[i]
		}
	}
	return nil
}
func IsBuiltin(id string) bool { return findBuiltin(id) != nil }
func BuiltinThemeInfos() []ThemeInfo {
	out := make([]ThemeInfo, 0, len(builtins()))
	for _, t := range builtins() {
		sample := make([]string, 0, 6)
		for _, h := range t.head {
			if len(sample) == 6 {
				break
			}
			sample = append(sample, h.handle)
		}
		out = append(out, ThemeInfo{t.id, t.label, len(t.head) + len(t.firsts)*len(t.lasts), sample})
	}
	return out
}
func free(title string, used map[string]struct{}) bool { _, ok := used[Lower(title)]; return !ok }
func numericFallback(base string, used map[string]struct{}) Allocated {
	for n := uint64(2); ; n++ {
		title := fmt.Sprintf("%s #%d", base, n)
		if free(title, used) {
			return Allocated{title, base, title}
		}
	}
}
func (t builtinTheme) allocate(used map[string]struct{}) Allocated {
	for _, h := range t.head {
		if free(h.handle, used) {
			return Allocated{h.handle, h.handle, h.full}
		}
	}
	if len(t.firsts) > 0 && len(t.lasts) > 0 {
		for _, first := range t.firsts {
			for _, last := range t.lasts {
				title := first + " " + last
				if free(title, used) {
					return Allocated{title, last, title}
				}
			}
		}
	}
	base := "Agent"
	if len(t.head) > 0 {
		base = t.head[0].handle
	}
	return numericFallback(base, used)
}
func AllocateBuiltin(id string, used map[string]struct{}) *Allocated {
	t := findBuiltin(id)
	if t == nil {
		return nil
	}
	a := t.allocate(used)
	return &a
}
func AllocateCustom(names []string, used map[string]struct{}) Allocated {
	clean := make([]string, 0, len(names))
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n != "" {
			clean = append(clean, n)
		}
	}
	if len(clean) == 0 {
		return numericFallback("Agent", used)
	}
	for _, n := range clean {
		if free(n, used) {
			return Allocated{n, n, n}
		}
	}
	for suffix := uint64(2); ; suffix++ {
		for _, n := range clean {
			title := fmt.Sprintf("%s #%d", n, suffix)
			if free(title, used) {
				return Allocated{title, n, title}
			}
		}
	}
}
func fold(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case 'á', 'à', 'â', 'ä', 'ã', 'å':
			r = 'a'
		case 'é', 'è', 'ê', 'ë':
			r = 'e'
		case 'í', 'ì', 'î', 'ï':
			r = 'i'
		case 'ó', 'ò', 'ô', 'ö', 'õ', 'ø':
			r = 'o'
		case 'ú', 'ù', 'û', 'ü':
			r = 'u'
		case 'ñ':
			r = 'n'
		case 'ç':
			r = 'c'
		default:
			if r >= 'A' && r <= 'Z' {
				r += 32
			}
		}
		b.WriteRune(r)
	}
	return b.String()
}
func cleanToken(s string) string { return strings.TrimRight(strings.TrimLeft(s, "@"), ",:;") }
func stripLeadingWords(text string, n int) string {
	rest := text
	for i := 0; i < n; i++ {
		rest = strings.TrimLeftFunc(rest, unicode.IsSpace)
		at := strings.IndexFunc(rest, unicode.IsSpace)
		if at < 0 {
			rest = ""
			break
		}
		rest = rest[at:]
	}
	return strings.TrimLeftFunc(rest, unicode.IsSpace)
}
func ResolveAddress(text string, sessions []Addressable) Addressed {
	unchanged := Addressed{Targets: []string{}, Text: text}
	trimmed := strings.TrimLeftFunc(text, unicode.IsSpace)
	words := strings.Fields(trimmed)
	if len(words) == 0 {
		return unchanged
	}
	first := Lower(cleanToken(words[0]))
	switch first {
	case "all", "everyone", "broadcast", "everybody":
		targets := make([]string, 0, len(sessions))
		for _, s := range sessions {
			targets = append(targets, s.ID)
		}
		return Addressed{targets, stripLeadingWords(trimmed, 1), true}
	}
	sets := make([]map[string]struct{}, len(sessions))
	for i, s := range sessions {
		m := map[string]struct{}{fold(s.Handle): {}, fold(s.Title): {}}
		for _, w := range strings.Fields(s.Full) {
			m[fold(w)] = struct{}{}
		}
		sets[i] = m
	}
	targets := []string{}
	seen := map[string]bool{}
	consumed := 0
	endedColon := false
	for i, w := range words {
		bare := cleanToken(w)
		if bare == "" {
			break
		}
		lower := Lower(bare)
		if (lower == "and" || lower == "&") && len(targets) > 0 {
			consumed = i + 1
			continue
		}
		f := fold(bare)
		matched := false
		for j, s := range sessions {
			if _, ok := sets[j][f]; ok && !seen[s.ID] {
				targets = append(targets, s.ID)
				seen[s.ID] = true
				matched = true
			}
		}
		if !matched {
			break
		}
		consumed = i + 1
		if strings.HasSuffix(strings.TrimRightFunc(w, unicode.IsSpace), ":") {
			endedColon = true
			break
		}
	}
	if len(targets) == 0 {
		return unchanged
	}
	rest := stripLeadingWords(trimmed, consumed)
	if !endedColon {
		rest = strings.TrimLeftFunc(strings.TrimLeft(rest, ":,"), unicode.IsSpace)
	}
	return Addressed{targets, rest, false}
}
