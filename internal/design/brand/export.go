package brand

import (
	"bytes"
	"encoding/json"
	"math"
	"otto/internal/orderedjson"
	"strconv"
	"strings"
)

// ExportFormat is the source Brand Kit download format, independent of HTTP.
type ExportFormat uint8

const (
	ExportCSS ExportFormat = iota
	ExportTailwind
	ExportDTCG
	brandSchema = "otto-brand/1"
)

func ParseExportFormat(s string) (ExportFormat, bool) {
	switch asciiLower(strings.TrimSpace(s)) {
	case "css":
		return ExportCSS, true
	case "tailwind":
		return ExportTailwind, true
	case "dtcg", "json":
		return ExportDTCG, true
	}
	return 0, false
}
func (f ExportFormat) MIME() string {
	if f == ExportDTCG {
		return "application/json"
	}
	return "text/css; charset=utf-8"
}
func (f ExportFormat) FileName(slug string) string {
	switch f {
	case ExportTailwind:
		return slug + ".theme.css"
	case ExportDTCG:
		return slug + ".tokens.json"
	default:
		return slug + ".tokens.css"
	}
}
func Slug(name string) string {
	var out strings.Builder
	dash := false
	for _, c := range name {
		if c >= 'A' && c <= 'Z' {
			c += 32
		}
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' {
			out.WriteRune(c)
			dash = false
		} else if !dash && out.Len() > 0 {
			out.WriteByte('-')
			dash = true
		}
		if out.Len() >= 60 {
			break
		}
	}
	s := strings.Trim(out.String(), "-")
	if s == "" {
		return "brand"
	}
	return s
}
func Export(m BrandModel, f ExportFormat) string {
	switch f {
	case ExportTailwind:
		return exportTailwind(m)
	case ExportDTCG:
		raw, e := orderedjson.Marshal(exportDTCG(m))
		if e != nil {
			return "{}\n"
		}
		var out bytes.Buffer
		if json.Indent(&out, raw, "", "  ") != nil {
			return "{}\n"
		}
		out.WriteByte('\n')
		return out.String()
	default:
		return exportCSS(m)
	}
}
func commentName(m BrandModel) string {
	name := strings.TrimSpace(m.Name)
	if name == "" {
		name = "Brand kit"
	}
	name = strings.ReplaceAll(name, "*/", "* /")
	return strings.NewReplacer("\n", " ", "\r", " ").Replace(name)
}
func exportCSS(m BrandModel) string {
	var out strings.Builder
	out.WriteString("/* " + commentName(m) + " — " + brandSchema + " tokens, exported from Otto Design Hall */\n:root {\n")
	for _, v := range m.CSSVars() {
		out.WriteString("  " + v.Name + ": " + v.Value + ";\n")
	}
	out.WriteString("}\n")
	return out.String()
}
func exportTailwind(m BrandModel) string {
	var out strings.Builder
	out.WriteString("/* " + commentName(m) + " — Tailwind v4 theme from " + brandSchema + ", exported from Otto Design Hall */\n@theme {\n")
	line := func(k, v string) { out.WriteString("  " + k + ": " + v + ";\n") }
	for _, c := range m.Colors {
		line("--color-"+CSSIdent(c.Name), c.Hex)
	}
	for _, f := range m.Fonts {
		line("--font-"+CSSIdent(f.Name), f.Stack)
	}
	for _, t := range m.Types {
		n := "--text-" + CSSIdent(t.Name)
		line(n, FmtNum(t.Size)+"px")
		line(n+"--line-height", FmtNum(t.Line)+"px")
		line(n+"--font-weight", strconv.Itoa(int(t.Weight)))
	}
	for _, r := range m.Radius {
		line("--radius-"+CSSIdent(r.Name), FmtNum(r.PX)+"px")
	}
	for _, s := range m.Space {
		line("--spacing-"+CSSIdent(s.Name), FmtNum(s.PX)+"px")
	}
	out.WriteString("}\n")
	return out.String()
}
func splitStack(stack string) []any {
	out := []any{}
	for _, s := range strings.Split(stack, ",") {
		s = strings.TrimSpace(strings.Trim(strings.TrimSpace(s), "\"'"))
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

// Use actual insertion-ordered Values, including direct f64 values, so serde's
// key order, integral dimensions and explicit floating-point .0 survive export.
func brandObject(kv ...any) *orderedjson.Object {
	o := orderedjson.New()
	for i := 0; i < len(kv); i += 2 {
		o.Set(kv[i].(string), kv[i+1])
	}
	return o
}
func dimension(px float64) *orderedjson.Object {
	var value any
	if math.Trunc(px) == px && math.Abs(px) < 1e15 {
		value = int64(px)
	} else {
		value = math.Round(px*1000) / 1000
	}
	return brandObject("value", value, "unit", "px")
}
func withDescription(tok *orderedjson.Object, d *string) *orderedjson.Object {
	if d != nil && strings.TrimSpace(*d) != "" {
		tok.Set("$description", *d)
	}
	return tok
}
func exportDTCG(m BrandModel) *orderedjson.Object {
	root := orderedjson.New()
	if strings.TrimSpace(m.Name) != "" {
		root.Set("$description", m.Name)
	}
	if len(m.Colors) > 0 {
		g := brandObject("$type", "color")
		for _, c := range m.Colors {
			g.Set(c.Name, withDescription(brandObject("$value", c.Hex), c.Description))
		}
		root.Set("color", g)
	}
	if len(m.Fonts) > 0 {
		g := brandObject("$type", "fontFamily")
		for _, f := range m.Fonts {
			t := brandObject("$value", splitStack(f.Stack))
			if len(f.Weights) > 0 {
				t.Set("$extensions", brandObject("dev.otto.brand", brandObject("weights", f.Weights)))
			}
			g.Set(f.Name, t)
		}
		root.Set("font", g)
	}
	if len(m.Types) > 0 {
		g := brandObject("$type", "typography")
		for _, t := range m.Types {
			v := orderedjson.New()
			if f := m.FontForStyle(t.Name); f != nil {
				v.Set("fontFamily", "{font."+f.Name+"}")
			}
			v.Set("fontSize", dimension(t.Size))
			v.Set("fontWeight", t.Weight)
			v.Set("lineHeight", math.Round((t.Line/t.Size)*1000)/1000)
			v.Set("letterSpacing", dimension(0))
			g.Set(t.Name, brandObject("$value", v))
		}
		root.Set("type", g)
	}
	for _, group := range []struct {
		name string
		toks []PxTok
	}{{"radius", m.Radius}, {"space", m.Space}} {
		if len(group.toks) == 0 {
			continue
		}
		g := brandObject("$type", "dimension")
		for _, r := range group.toks {
			g.Set(r.Name, withDescription(brandObject("$value", dimension(r.PX)), r.Description))
		}
		root.Set(group.name, g)
	}
	ext := brandObject("schema", brandSchema, "name", m.Name)
	if len(m.Logos) > 0 {
		logos := []any{}
		for _, l := range m.Logos {
			logos = append(logos, brandObject("name", l.Name, "kind", l.Kind, "asset", l.Asset))
		}
		ext.Set("logos", logos)
	}
	if m.Voice != nil {
		ext.Set("voice", orderedjson.Clone(m.Voice))
	}
	if m.Imagery != nil {
		ext.Set("imagery", orderedjson.Clone(m.Imagery))
	}
	root.Set("$extensions", brandObject("dev.otto.brand", ext))
	return root
}
