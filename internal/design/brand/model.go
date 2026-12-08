// Package brand holds the actual shared source BrandModel used by Site Studio
// and Brand Kit consumers. It owns no state, rendering process or HTTP policy.
package brand

import (
	"encoding/json"
	"math"
	"otto/internal/designhall"
	"otto/internal/orderedjson"
	"strconv"
	"strings"
)

type ColorTok struct {
	Name, Hex   string
	Description *string
}
type FontTok struct {
	Name, Stack string
	Weights     []uint16
}
type TypeTok struct {
	Name       string
	Size, Line float64
	Weight     uint16
}
type PxTok struct {
	Name        string
	PX          float64
	Description *string
}
type Logo struct {
	Name, Kind string
	Asset      *string
}
type BrandModel struct {
	Name           string
	Colors         []ColorTok
	Fonts          []FontTok
	Types          []TypeTok
	Radius, Space  []PxTok
	Logos          []Logo
	Voice, Imagery any
}
type CSSProperty struct{ Name, Value string }

func object(v any) *orderedjson.Object { o, _ := v.(*orderedjson.Object); return o }
func get(v any, k string) any          { x, _ := object(v).Get(k); return x }
func text(v any) string                { s, _ := v.(string); return s }
func take(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}
func FromBytes(b []byte) BrandModel {
	v, e := orderedjson.Decode(b)
	if e != nil {
		return BrandModel{}
	}
	return FromValue(v)
}
func entries(root any, group string, visit func(string, *orderedjson.Object)) {
	n := 0
	object(get(root, group)).Range(func(k string, v any) bool {
		if !designhall.ValidTokenName(k) || object(v) == nil {
			return true
		}
		if n == 64 {
			return false
		}
		n++
		visit(k, object(v))
		return true
	})
}
func description(o any) *string {
	if s, ok := get(o, "$description").(string); ok {
		s = take(s, 2000)
		return &s
	}
	return nil
}
func px(v any) (float64, bool) {
	var f float64
	switch n := v.(type) {
	case json.Number:
		var e error
		f, e = strconv.ParseFloat(string(n), 64)
		if e != nil {
			return 0, false
		}
	case float64:
		f = n
	default:
		return 0, false
	}
	return f, !math.IsNaN(f) && !math.IsInf(f, 0) && f >= 0 && f <= 10000
}
func weight(v any) (uint16, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	u, e := strconv.ParseUint(string(n), 10, 64)
	return uint16(u), e == nil && u >= 1 && u <= 1000
}
func FromValue(v any) BrandModel {
	if object(v) == nil {
		return BrandModel{}
	}
	m := BrandModel{Name: take(text(get(v, "name")), 200)}
	entries(v, "color", func(k string, o *orderedjson.Object) {
		if s, ok := get(o, "$value").(string); ok {
			if hex := designhall.NormalizeHex(s); hex != nil {
				m.Colors = append(m.Colors, ColorTok{k, *hex, description(o)})
			}
		}
	})
	entries(v, "font", func(k string, o *orderedjson.Object) {
		if k != "display" && k != "body" && k != "mono" {
			return
		}
		s, ok := get(o, "$value").(string)
		if !ok {
			return
		}
		s = CleanCSSValue(s)
		if s == "" {
			return
		}
		f := FontTok{Name: k, Stack: s}
		if a, ok := get(o, "weights").([]any); ok {
			for _, v := range a {
				if w, ok := weight(v); ok {
					f.Weights = append(f.Weights, w)
					if len(f.Weights) == 9 {
						break
					}
				}
			}
		}
		m.Fonts = append(m.Fonts, f)
	})
	entries(v, "type", func(k string, o *orderedjson.Object) {
		size, a := px(get(o, "size"))
		line, b := px(get(o, "line"))
		w, c := weight(get(o, "weight"))
		if a && b && c && size > 0 && line > 0 {
			m.Types = append(m.Types, TypeTok{k, size, line, w})
		}
	})
	entries(v, "radius", func(k string, o *orderedjson.Object) {
		if n, ok := px(get(o, "$value")); ok {
			m.Radius = append(m.Radius, PxTok{k, n, description(o)})
		}
	})
	entries(v, "space", func(k string, o *orderedjson.Object) {
		if n, ok := px(get(o, "$value")); ok {
			m.Space = append(m.Space, PxTok{k, n, description(o)})
		}
	})
	if logos, ok := get(v, "logos").([]any); ok {
		n := 0
		for _, v := range logos {
			if object(v) == nil {
				continue
			}
			if n == 16 {
				break
			}
			n++
			name, a := get(v, "name").(string)
			kind, b := get(v, "kind").(string)
			if !a || !b || (kind != "full" && kind != "mark" && kind != "mono") {
				continue
			}
			l := Logo{Name: take(name, 200), Kind: kind}
			if s, ok := get(v, "asset").(string); ok && designhall.ValidBrandAsset(s) {
				l.Asset = &s
			}
			m.Logos = append(m.Logos, l)
		}
	}
	if o := get(v, "voice"); object(o) != nil {
		m.Voice = orderedjson.Clone(o)
	}
	if o := get(v, "imagery"); object(o) != nil {
		m.Imagery = orderedjson.Clone(o)
	}
	return m
}
func (m BrandModel) Flat() map[string]string {
	out := map[string]string{}
	for _, c := range m.Colors {
		out["color."+c.Name] = c.Hex
	}
	for _, f := range m.Fonts {
		out["font."+f.Name] = f.Stack
	}
	for _, t := range m.Types {
		out["type."+t.Name] = FmtNum(t.Size) + "/" + FmtNum(t.Line) + "/" + strconv.Itoa(int(t.Weight))
	}
	for _, r := range m.Radius {
		out["radius."+r.Name] = FmtNum(r.PX) + "px"
	}
	for _, r := range m.Space {
		out["space."+r.Name] = FmtNum(r.PX) + "px"
	}
	return out
}
func (m BrandModel) CSSVars() []CSSProperty {
	out := []CSSProperty{}
	add := func(k, v string) { out = append(out, CSSProperty{k, v}) }
	for _, c := range m.Colors {
		add(CSSVar("color", c.Name), c.Hex)
	}
	for _, f := range m.Fonts {
		add(CSSVar("font", f.Name), f.Stack)
	}
	for _, t := range m.Types {
		base := CSSVar("type", t.Name)
		add(base+"-size", FmtNum(t.Size)+"px")
		add(base+"-line", FmtNum(t.Line)+"px")
		add(base+"-weight", strconv.Itoa(int(t.Weight)))
	}
	for _, r := range m.Radius {
		add(CSSVar("radius", r.Name), FmtNum(r.PX)+"px")
	}
	for _, r := range m.Space {
		add(CSSVar("space", r.Name), FmtNum(r.PX)+"px")
	}
	return out
}
func (m BrandModel) FontForStyle(style string) *FontTok {
	role := FontRoleForStyle(style)
	for i := range m.Fonts {
		if m.Fonts[i].Name == role {
			return &m.Fonts[i]
		}
	}
	if len(m.Fonts) > 0 {
		return &m.Fonts[0]
	}
	return nil
}
func FontRoleForStyle(style string) string {
	s := asciiLower(style)
	heading := len(s) == 2 && s[0] == 'h' && s[1] >= '0' && s[1] <= '9'
	if strings.Contains(s, "mono") || strings.Contains(s, "code") {
		return "mono"
	}
	if heading || strings.Contains(s, "display") || strings.Contains(s, "headline") || strings.Contains(s, "title") || strings.Contains(s, "hero") {
		return "display"
	}
	return "body"
}
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}
func CSSIdent(name string) string {
	var b strings.Builder
	var prev rune
	for _, c := range name {
		if c >= 'A' && c <= 'Z' {
			if prev >= 'a' && prev <= 'z' || prev >= '0' && prev <= '9' {
				b.WriteByte('-')
			}
			b.WriteRune(c + 32)
		} else if c == '_' {
			b.WriteByte('-')
		} else {
			b.WriteRune(c)
		}
		prev = c
	}
	return b.String()
}
func CSSVar(group, name string) string { return "--brand-" + group + "-" + CSSIdent(name) }
func FmtNum(n float64) string {
	if math.Trunc(n) == n && math.Abs(n) < 1e15 {
		return strconv.FormatInt(int64(n), 10)
	}
	r := math.Round(n*1000) / 1000
	if math.IsNaN(r) {
		return "NaN"
	}
	if math.IsInf(r, 1) {
		return "inf"
	}
	if math.IsInf(r, -1) {
		return "-inf"
	}
	return strconv.FormatFloat(r, 'f', -1, 64)
}
func CleanCSSValue(s string) string {
	return strings.TrimSpace(strings.Map(func(c rune) rune {
		switch c {
		case ';', '{', '}', '<', '>', '\\', '\n', '\r':
			return -1
		}
		return c
	}, s))
}
