package site

import (
	"encoding/json"
	"fmt"
	"math"
	"otto/internal/design/brand"
	"otto/internal/orderedjson"
	"otto/internal/rustfloat"
	"otto/internal/serdejson"
	"strconv"
	"strings"
	"unicode"
)

const DefaultPrimary = "#5B3DF5"
const DefaultAccent = "#FFB547"
const DefaultInk = "#14122B"
const DefaultSurface = "#FFFFFF"
const DefaultSurfaceAlt = "#F6F4FF"
const DefaultFontDisplay = "\"Inter Display\", Inter, ui-sans-serif, system-ui, -apple-system, \"Segoe UI\", sans-serif"
const DefaultFontBody = "Inter, ui-sans-serif, system-ui, -apple-system, \"Segoe UI\", sans-serif"
const DefaultRadius = "14px"

type BrandToken struct{ Path, CSSVar, Value string }
type Theme struct {
	Tokens                                                                       []BrandToken
	Primary, Accent, Ink, Surface, SurfaceAlt, Paper, Night, OnPrimary, OnAccent string
	SlotCSS                                                                      []brand.CSSProperty
}
type Background struct {
	CSS, Preset *string
	Tone        string
}
type slot struct {
	Name  string
	Paths []string
}

var slots = []slot{{"primary", []string{"color.primary", "color.brand", "color.main"}}, {"accent", []string{"color.accent", "color.secondary", "color.highlight"}}, {"ink", []string{"color.ink", "color.text", "color.foreground", "color.fg"}}, {"surface", []string{"color.surface", "color.background", "color.bg", "color.paper"}}, {"surface-alt", []string{"color.surface-alt", "color.subtle", "color.muted-surface", "color.canvas"}}, {"font-display", []string{"font.display", "font.heading", "font.headline", "font.title"}}, {"font-body", []string{"font.body", "font.text", "font.base", "font.sans"}}, {"radius", []string{"radius.card", "radius.m", "radius.md", "radius.default", "radius.base"}}}

func CSSValue(v string) string {
	v = strings.TrimSpace(strings.Map(func(c rune) rune {
		if c < 32 {
			return -1
		}
		switch c {
		case ';', '{', '}', '<', '>', '\\':
			return -1
		}
		return c
	}, v))
	r := []rune(v)
	if len(r) > 200 {
		return string(r[:200])
	}
	return v
}
func lowerASCII(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}
func TokenSlug(s string) string {
	var spaced strings.Builder
	var prev rune
	for _, c := range s {
		if c >= 'A' && c <= 'Z' && (prev >= 'a' && prev <= 'z' || prev >= '0' && prev <= '9') {
			spaced.WriteByte('-')
		}
		spaced.WriteRune(c)
		prev = c
	}
	var out strings.Builder
	dash := false
	for _, c := range lowerASCII(spaced.String()) {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			c = '-'
		}
		if c == '-' && dash {
			continue
		}
		out.WriteRune(c)
		dash = c == '-'
	}
	return strings.Trim(out.String(), "-")
}
func variable(name string) string { return "var(" + name + ")" }
func ParseColor(v string) *[3]float64 {
	s := lowerASCII(strings.TrimSpace(v))
	if h, ok := strings.CutPrefix(s, "#"); ok {
		for _, c := range h {
			if !(c >= 'a' && c <= 'f' || c >= '0' && c <= '9') {
				return nil
			}
		}
		if len(h) == 3 {
			h = string([]byte{h[0], h[0], h[1], h[1], h[2], h[2]})
		} else if len(h) == 8 {
			h = h[:6]
		} else if len(h) != 6 {
			return nil
		}
		var out [3]float64
		for i := range out {
			n, e := strconv.ParseUint(h[i*2:i*2+2], 16, 8)
			if e != nil {
				return nil
			}
			out[i] = float64(n)
		}
		return &out
	}
	rest, ok := strings.CutPrefix(s, "rgba(")
	if !ok {
		rest, ok = strings.CutPrefix(s, "rgb(")
	}
	if !ok {
		return nil
	}
	values := strings.FieldsFunc(rest, func(c rune) bool { return unicode.IsSpace(c) || c == ',' || c == ')' || c == '/' })
	if len(values) < 3 {
		return nil
	}
	var out [3]float64
	for i := range out {
		n, ok := rustfloat.Parse(values[i])
		if !ok || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 || n > 255 {
			return nil
		}
		out[i] = n
	}
	return &out
}
func Luminance(v string) *float64 {
	c := ParseColor(v)
	if c == nil {
		return nil
	}
	lin := func(x float64) float64 {
		n := x / 255
		if n <= .03928 {
			return n / 12.92
		}
		return math.Pow((n+.055)/1.055, 2.4)
	}
	out := .2126*lin(c[0]) + .7152*lin(c[1]) + .0722*lin(c[2])
	return &out
}
func Contrast(a, b string) *float64 {
	la, lb := Luminance(a), Luminance(b)
	if la == nil || lb == nil {
		return nil
	}
	hi, lo := math.Max(*la, *lb), math.Min(*la, *lb)
	n := math.Round((hi+.05)/(lo+.05)*10) / 10
	return &n
}
func Mix(a, b string, t float64) string {
	ca, cb := ParseColor(a), ParseColor(b)
	if ca == nil || cb == nil {
		return a
	}
	out := "#"
	for i := range ca {
		n := math.Round(ca[i] + (cb[i]-ca[i])*t)
		if math.IsNaN(n) {
			n = 0
		}
		n = math.Min(255, math.Max(0, n))
		out += fmt.Sprintf("%02x", uint8(n))
	}
	return out
}
func obj(v any) *orderedjson.Object { o, _ := v.(*orderedjson.Object); return o }
func get(v any, k string) any       { x, _ := obj(v).Get(k); return x }
func scalar(v any) *string {
	switch n := v.(type) {
	case string:
		return &n
	case float64:
		if !math.IsNaN(n) && !math.IsInf(n, 0) {
			s := string(serdejson.MarshalFloat64(n))
			return &s
		}
	case json.Number:
		f, e := strconv.ParseFloat(string(n), 64)
		if e == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			s := string(n)
			return &s
		}
	}
	return nil
}
func TokensOf(kit any) []BrandToken {
	out := []BrandToken{}
	if kit == nil {
		return out
	}
	m := brand.FromValue(kit)
	push := func(path, name, raw string) {
		value := CSSValue(raw)
		if value == "" || len(out) >= 400 {
			return
		}
		for _, t := range out {
			if t.Path == path {
				return
			}
		}
		out = append(out, BrandToken{path, name, value})
	}
	for _, c := range m.Colors {
		push("color."+c.Name, brand.CSSVar("color", c.Name), c.Hex)
	}
	for _, f := range m.Fonts {
		push("font."+f.Name, brand.CSSVar("font", f.Name), f.Stack)
	}
	for _, t := range m.Types {
		base := brand.CSSVar("type", t.Name)
		push("type."+t.Name+".size", base+"-size", brand.FmtNum(t.Size)+"px")
		push("type."+t.Name+".line", base+"-line", brand.FmtNum(t.Line)+"px")
		push("type."+t.Name+".weight", base+"-weight", strconv.Itoa(int(t.Weight)))
	}
	for _, r := range m.Radius {
		push("radius."+r.Name, brand.CSSVar("radius", r.Name), brand.FmtNum(r.PX)+"px")
	}
	for _, r := range m.Space {
		push("space."+r.Name, brand.CSSVar("space", r.Name), brand.FmtNum(r.PX)+"px")
	}
	for _, t := range legacyTokens(kit) {
		duplicate := false
		for _, k := range out {
			duplicate = duplicate || k.Path == t.Path || k.CSSVar == t.CSSVar
		}
		if !duplicate && len(out) < 400 {
			out = append(out, t)
		}
	}
	return out
}
func legacyTokens(doc any) []BrandToken {
	out := []BrandToken{}
	push := func(path []string, raw string) {
		segs := []string{}
		for _, s := range path {
			if v := TokenSlug(s); v != "" {
				segs = append(segs, v)
			}
		}
		if len(segs) < 2 {
			return
		}
		p, value := strings.Join(segs, "."), CSSValue(raw)
		if value == "" || len(out) >= 400 {
			return
		}
		for _, t := range out {
			if t.Path == p {
				return
			}
		}
		out = append(out, BrandToken{p, "--brand-" + strings.Join(segs, "-"), value})
	}
	var walk func(string, any, []string, int)
	walk = func(group string, node any, path []string, depth int) {
		if depth > 4 {
			return
		}
		obj(node).Range(func(k string, v any) bool {
			if strings.HasPrefix(k, "$") {
				return true
			}
			here := append(append([]string{}, path...), k)
			value, present := obj(v).Get("$value")
			if present {
				if s := scalar(value); s != nil {
					push(here, *s)
				} else if group == "typography" {
					if family := scalar(get(value, "fontFamily")); family != nil {
						p := append([]string{"font"}, here[1:]...)
						push(p, *family)
					}
				}
			} else if s := scalar(v); s != nil {
				push(here, *s)
			} else {
				walk(group, v, here, depth+1)
			}
			return true
		})
	}
	skip := map[string]bool{"type": true, "version": true, "name": true, "description": true, "logos": true, "voice": true, "meta": true, "notes": true}
	obj(doc).Range(func(group string, v any) bool {
		if !strings.HasPrefix(group, "$") && !skip[group] {
			walk(group, v, []string{group}, 0)
		}
		return true
	})
	return out
}
func ThemeFromKit(kit any) Theme {
	t := Theme{Tokens: TokensOf(kit), SlotCSS: []brand.CSSProperty{}}
	find := func(name string) *BrandToken {
		for _, s := range slots {
			if s.Name != name {
				continue
			}
			for _, p := range s.Paths {
				asVar := "--brand-" + strings.Replace(p, ".", "-", 1)
				for i := range t.Tokens {
					k := &t.Tokens[i]
					if k.Path == p || k.CSSVar == asVar {
						return k
					}
				}
			}
		}
		prefix := ""
		if name == "primary" {
			prefix = "color."
		} else if name == "radius" {
			prefix = "radius."
		}
		if prefix != "" {
			for i := range t.Tokens {
				if strings.HasPrefix(t.Tokens[i].Path, prefix) {
					return &t.Tokens[i]
				}
			}
		}
		return nil
	}
	pick := func(name, fallback string) (string, bool) {
		if tok := find(name); tok != nil {
			t.SlotCSS = append(t.SlotCSS, brand.CSSProperty{Name: name, Value: variable(tok.CSSVar)})
			return tok.Value, true
		}
		t.SlotCSS = append(t.SlotCSS, brand.CSSProperty{Name: name, Value: fallback})
		return fallback, false
	}
	var primary, surface bool
	t.Primary, primary = pick("primary", DefaultPrimary)
	t.Accent, _ = pick("accent", DefaultAccent)
	t.Ink, _ = pick("ink", DefaultInk)
	t.Surface, surface = pick("surface", DefaultSurface)
	alt := DefaultSurfaceAlt
	if primary || surface {
		alt = Mix(t.Surface, t.Primary, .06)
	}
	t.SurfaceAlt, _ = pick("surface-alt", alt)
	pick("font-display", DefaultFontDisplay)
	pick("font-body", DefaultFontBody)
	pick("radius", DefaultRadius)
	ls, li := 1.0, 0.0
	if v := Luminance(t.Surface); v != nil {
		ls = *v
	}
	if v := Luminance(t.Ink); v != nil {
		li = *v
	}
	if ls >= li {
		t.Paper, t.Night = t.Surface, t.Ink
	} else {
		t.Paper, t.Night = t.Ink, t.Surface
	}
	best := func(bg string) string {
		a, b := 0.0, 0.0
		if c := Contrast(t.Paper, bg); c != nil {
			a = *c
		}
		if c := Contrast(t.Night, bg); c != nil {
			b = *c
		}
		if a >= b {
			return t.Paper
		}
		return t.Night
	}
	t.OnPrimary, t.OnAccent = best(t.Primary), best(t.Accent)
	return t
}
func (t Theme) slot(name string) string {
	for _, s := range t.SlotCSS {
		if s.Name == name {
			return s.Value
		}
	}
	return ""
}
func (t Theme) Declarations() []brand.CSSProperty {
	out := []brand.CSSProperty{}
	for _, v := range t.Tokens {
		out = append(out, brand.CSSProperty{Name: v.CSSVar, Value: v.Value})
	}
	add := func(k, v string) { out = append(out, brand.CSSProperty{Name: k, Value: v}) }
	for _, s := range []string{"primary", "accent", "ink", "surface", "surface-alt"} {
		add("--os-"+s, t.slot(s))
	}
	paper := "--os-ink"
	if t.Paper == t.Surface {
		paper = "--os-surface"
	}
	night := "--os-surface"
	if t.Night == t.Ink {
		night = "--os-ink"
	}
	onPrimary, onAccent := "--os-night", "--os-night"
	if t.OnPrimary == t.Paper {
		onPrimary = "--os-paper"
	}
	if t.OnAccent == t.Paper {
		onAccent = "--os-paper"
	}
	add("--os-paper", variable(paper))
	add("--os-night", variable(night))
	add("--os-on-primary", variable(onPrimary))
	add("--os-on-accent", variable(onAccent))
	add("--os-font-display", t.slot("font-display"))
	add("--os-font-body", t.slot("font-body"))
	add("--os-radius", t.slot("radius"))
	return out
}
func (t Theme) CSS() string {
	lines := []string{}
	for _, v := range t.Declarations() {
		lines = append(lines, "  "+v.Name+": "+v.Value+";")
	}
	return ".os-site {\n" + strings.Join(lines, "\n") + "\n}\n"
}
func (t Theme) DocumentCSS() string {
	return "html { -webkit-text-size-adjust: 100%; }\nbody { margin: 0; background: " + CSSValue(t.Surface) + "; }\n"
}
func (t Theme) ToneFor(color string) string {
	a, b := 21.0, 0.0
	if v := Contrast(t.Night, color); v != nil {
		a = *v
	}
	if v := Contrast(t.Paper, color); v != nil {
		b = *v
	}
	if a >= b {
		return "light"
	}
	return "dark"
}
func (t Theme) Background(bg string) Background {
	base := func(color string, css, preset *string) Background { return Background{css, preset, t.ToneFor(color)} }
	v := strings.TrimSpace(bg)
	if v == "" {
		return base(t.Surface, nil, nil)
	}
	if path, ok := strings.CutPrefix(v, "token:"); ok {
		path = strings.TrimSpace(path)
		group, name, _ := strings.Cut(path, ".")
		asVar := "--brand-" + group + "-" + brand.CSSIdent(name)
		var token *BrandToken
		for i := range t.Tokens {
			if t.Tokens[i].Path == path {
				token = &t.Tokens[i]
				break
			}
		}
		if token == nil {
			for i := range t.Tokens {
				if t.Tokens[i].CSSVar == asVar {
					token = &t.Tokens[i]
					break
				}
			}
		}
		if token != nil {
			color := t.Surface
			if ParseColor(token.Value) != nil {
				color = token.Value
			}
			css := variable(token.CSSVar)
			return base(color, &css, nil)
		}
		aliases := map[string][2]string{"color.primary": {t.Primary, "--os-primary"}, "color.accent": {t.Accent, "--os-accent"}, "color.ink": {t.Ink, "--os-ink"}, "color.surface": {t.Surface, "--os-surface"}, "color.surface-alt": {t.SurfaceAlt, "--os-surface-alt"}}
		if a, ok := aliases[path]; ok {
			css := variable(a[1])
			return base(a[0], &css, nil)
		}
		return base(t.Surface, nil, nil)
	}
	if p, ok := strings.CutPrefix(v, "gradient:"); ok {
		color, slot := "", ""
		switch p {
		case "soft":
			color, slot = t.SurfaceAlt, "--os-surface-alt"
		case "ink":
			color, slot = t.Night, "--os-night"
		case "primary", "sunset":
			color, slot = t.Primary, "--os-primary"
		default:
			return base(t.Surface, nil, nil)
		}
		css := variable(slot)
		return base(color, &css, &p)
	}
	if ParseColor(v) != nil {
		css := CSSValue(v)
		return base(v, &css, nil)
	}
	return base(t.Surface, nil, nil)
}
