package repomap

// Ignore/glob token semantics are adapted from ignore 0.4.33 / globset 0.4.20
// (Andrew Gallant), under the MIT notice in LICENSE-ignore-globset. Byte paths
// are mapped to Latin-1 runes before RE2 matching so ? still means ONE BYTE.
import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

type globToken struct {
	kind byte
	text string
}

func byteRunes(s string) string {
	r := make([]rune, len(s))
	for i := 0; i < len(s); i++ {
		r[i] = rune(s[i])
	}
	return string(r)
}
func literalRegex(s string) string { return regexp.QuoteMeta(byteRunes(s)) }
func classRegex(s string) string {
	var b strings.Builder
	for _, r := range byteRunes(s) {
		if strings.ContainsRune(`\]-^[`, r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

type globParser struct {
	runes         []rune
	pos           int
	unclosedClass bool
}

func (g *globParser) sequence(group bool) ([]globToken, error) {
	var tokens []globToken
	for g.pos < len(g.runes) {
		i := g.pos
		c := g.runes[i]
		g.pos++
		switch c {
		case ',', '}':
			if group {
				g.pos--
				return tokens, nil
			}
			if c == '}' {
				return nil, fmt.Errorf("unopened alternation")
			}
			tokens = append(tokens, globToken{'l', literalRegex(",")})
		case '{':
			var parts []string
			for {
				branch, e := g.sequence(true)
				if e != nil {
					return nil, e
				}
				re := tokensRegex(branch)
				if re != "" {
					parts = append(parts, re)
				}
				if g.pos >= len(g.runes) {
					return nil, fmt.Errorf("unclosed alternation")
				}
				end := g.runes[g.pos]
				g.pos++
				if end == '}' {
					break
				}
			}
			re := ""
			if len(parts) > 0 {
				re = "(?:" + strings.Join(parts, "|") + ")"
			}
			tokens = append(tokens, globToken{'a', re})
		case '\\':
			if g.pos >= len(g.runes) {
				return nil, fmt.Errorf("dangling escape")
			}
			tokens = append(tokens, globToken{'l', literalRegex(string(g.runes[g.pos]))})
			g.pos++
		case '?':
			tokens = append(tokens, globToken{'q', "[^/]"})
		case '[':
			if g.unclosedClass {
				tokens = append(tokens, globToken{'l', `\[`})
				continue
			}
			saved := g.pos
			neg := false
			if g.pos < len(g.runes) && (g.runes[g.pos] == '!' || g.runes[g.pos] == '^') {
				neg = true
				g.pos++
			}
			type span struct{ a, b rune }
			var spans []span
			first, inRange, closed := true, false, false
			for g.pos < len(g.runes) {
				r := g.runes[g.pos]
				g.pos++
				if r == ']' {
					if first {
						spans = append(spans, span{r, r})
					} else {
						closed = true
						break
					}
				} else if r == '-' {
					if first {
						spans = append(spans, span{r, r})
					} else if inRange {
						last := &spans[len(spans)-1]
						last.b = r
						if last.b < last.a {
							return nil, fmt.Errorf("invalid range")
						}
						inRange = false
					} else {
						inRange = true
					}
				} else if inRange {
					last := &spans[len(spans)-1]
					last.b = r
					if last.b < last.a {
						return nil, fmt.Errorf("invalid range")
					}
					inRange = false
				} else {
					spans = append(spans, span{r, r})
				}
				first = false
			}
			if !closed {
				g.pos = saved
				g.unclosedClass = true
				tokens = append(tokens, globToken{'l', `\[`})
				continue
			}
			if inRange {
				spans = append(spans, span{'-', '-'})
			}
			var re strings.Builder
			re.WriteByte('[')
			if neg {
				re.WriteByte('^')
			}
			for _, v := range spans {
				re.WriteString(classRegex(string(v.a)))
				if v.a != v.b {
					re.WriteByte('-')
					re.WriteString(classRegex(string(v.b)))
				}
			}
			re.WriteByte(']')
			tokens = append(tokens, globToken{'c', re.String()})
		case '*':
			if g.pos >= len(g.runes) || g.runes[g.pos] != '*' {
				tokens = append(tokens, globToken{'s', "[^/]*"})
				continue
			}
			g.pos++
			next := rune(0)
			if g.pos < len(g.runes) {
				next = g.runes[g.pos]
			}
			if len(tokens) == 0 {
				if next == 0 || next == '/' {
					tokens = append(tokens, globToken{'p', "(?:/?|.*/)"})
					if next == '/' {
						g.pos++
					}
				} else {
					tokens = append(tokens, globToken{'s', "[^/]*"}, globToken{'s', "[^/]*"})
				}
				continue
			}
			prev := rune(0)
			if i > 0 {
				prev = g.runes[i-1]
			}
			if prev != '/' && !(group && (prev == ',' || prev == '{')) {
				tokens = append(tokens, globToken{'s', "[^/]*"}, globToken{'s', "[^/]*"})
				continue
			}
			suffix := next == 0 || group && (next == ',' || next == '}')
			if !suffix && next != '/' {
				tokens = append(tokens, globToken{'s', "[^/]*"}, globToken{'s', "[^/]*"})
				continue
			}
			if next == '/' {
				g.pos++
			}
			last := tokens[len(tokens)-1]
			tokens = tokens[:len(tokens)-1]
			if last.kind == 'p' || last.kind == 'x' {
				tokens = append(tokens, last)
			} else if suffix {
				tokens = append(tokens, globToken{'x', "/.*"})
			} else {
				tokens = append(tokens, globToken{'r', "(?:/|/.*/)"})
			}
		default:
			tokens = append(tokens, globToken{'l', literalRegex(string(c))})
		}
	}
	if group {
		return nil, fmt.Errorf("unclosed alternation")
	}
	return tokens, nil
}
func tokensRegex(tokens []globToken) string {
	var b strings.Builder
	for _, t := range tokens {
		b.WriteString(t.text)
	}
	return b.String()
}

type ignorePattern struct {
	regex          *regexp.Regexp
	literal        string
	allow, dirOnly bool
}

// literalIgnore recognizes only positive anchored literals. Unsupported syntax
// stays on compileIgnore's original path. Its anchored quoted-byte regexp is
// exactly equivalent to comparing the normalized relative path's bytes.
func literalIgnore(line string) (ignorePattern, bool) {
	if !strings.HasPrefix(line, "/") || !utf8.ValidString(line) || strings.ContainsAny(line, `\*?[]{}`) {
		return ignorePattern{}, false
	}
	// Escaped trailing spaces cannot enter this branch (backslash falls back),
	// so compileIgnore always applies this same trailing-whitespace rule.
	line = strings.TrimRightFunc(line, unicode.IsSpace)
	line = strings.TrimPrefix(line, "/")
	dirOnly := strings.HasSuffix(line, "/")
	if dirOnly {
		line = strings.TrimSuffix(line, "/")
	}
	if line == "" {
		return ignorePattern{}, false
	}
	return ignorePattern{literal: line, dirOnly: dirOnly}, true
}

func compileIgnore(line string) (ignorePattern, bool) {
	if strings.HasPrefix(line, "#") {
		return ignorePattern{}, false
	}
	if !strings.HasSuffix(line, `\ `) {
		line = strings.TrimRightFunc(line, unicode.IsSpace)
	}
	if line == "" || !utf8.ValidString(line) {
		return ignorePattern{}, false
	}
	p := ignorePattern{}
	absolute := false
	if strings.HasPrefix(line, `\!`) || strings.HasPrefix(line, `\#`) {
		line = line[1:]
		absolute = strings.HasPrefix(line, "/")
	} else {
		if strings.HasPrefix(line, "!") {
			p.allow = true
			line = line[1:]
		}
		if strings.HasPrefix(line, "/") {
			absolute = true
			line = line[1:]
		}
	}
	if strings.HasSuffix(line, "/") {
		p.dirOnly = true
		line = strings.TrimSuffix(line, "/")
		line = strings.TrimSuffix(line, `\`)
	}
	if !absolute && !strings.Contains(line, "/") && !strings.HasPrefix(line, "**/") {
		line = "**/" + line
	}
	if strings.HasSuffix(line, "/**") {
		line += "/*"
	}
	g := globParser{runes: []rune(line)}
	tokens, e := g.sequence(false)
	if e != nil {
		return ignorePattern{}, false
	}
	re := tokensRegex(tokens)
	if len(tokens) == 1 && tokens[0].kind == 'p' {
		re = ".*"
	}
	p.regex, e = regexp.Compile("(?s)^" + re + "$")
	return p, e == nil
}
