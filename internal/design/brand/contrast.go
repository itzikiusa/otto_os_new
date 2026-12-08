package brand

import (
	"fmt"
	"math"
	"otto/internal/designhall"
	"otto/internal/orderedjson"
	"strconv"
)

const White = "#FFFFFF"
const maxContrastPairs = 2100

func Luminance(hex string) (float64, bool) {
	normalized := designhall.NormalizeHex(hex)
	if normalized == nil {
		return 0, false
	}
	h := (*normalized)[1:]
	var linear [3]float64
	for i := range linear {
		n, e := strconv.ParseUint(h[i*2:i*2+2], 16, 8)
		if e != nil {
			return 0, false
		}
		c := float64(n) / 255
		if c <= 0.04045 {
			linear[i] = c / 12.92
		} else {
			linear[i] = math.Pow((c+0.055)/1.055, 2.4)
		}
	}
	return 0.2126*linear[0] + 0.7152*linear[1] + 0.0722*linear[2], true
}
func Ratio(a, b string) (float64, bool) {
	la, ok := Luminance(a)
	if !ok {
		return 0, false
	}
	lb, ok := Luminance(b)
	if !ok {
		return 0, false
	}
	hi, lo := la, lb
	if la <= lb {
		hi, lo = lb, la
	}
	return math.Round((hi+0.05)/(lo+0.05)*100) / 100, true
}
func Level(r float64) string {
	if r >= 7 {
		return "AAA"
	}
	if r >= 4.5 {
		return "AA"
	}
	if r >= 3 {
		return "AA-large"
	}
	return "fail"
}

type InkRef struct {
	Name *string `json:"name"`
	Hex  string  `json:"hex"`
}
type ColorContrast struct {
	Name       string  `json:"name"`
	Hex        string  `json:"hex"`
	OnWhite    float64 `json:"on_white"`
	OnInk      float64 `json:"on_ink"`
	WhiteLevel string  `json:"white_level"`
	InkLevel   string  `json:"ink_level"`
}
type PairContrast struct {
	A     string  `json:"a"`
	B     string  `json:"b"`
	Ratio float64 `json:"ratio"`
	Level string  `json:"level"`
}
type ContrastReport struct {
	Ink    InkRef          `json:"ink"`
	Colors []ColorContrast `json:"colors"`
	Pairs  []PairContrast  `json:"pairs"`
}

func (r InkRef) MarshalJSON() ([]byte, error) {
	return orderedjson.Marshal(brandObject("name", r.Name, "hex", r.Hex))
}
func (c ColorContrast) MarshalJSON() ([]byte, error) {
	return orderedjson.Marshal(brandObject("name", c.Name, "hex", c.Hex, "on_white", c.OnWhite, "on_ink", c.OnInk, "white_level", c.WhiteLevel, "ink_level", c.InkLevel))
}
func (p PairContrast) MarshalJSON() ([]byte, error) {
	return orderedjson.Marshal(brandObject("a", p.A, "b", p.B, "ratio", p.Ratio, "level", p.Level))
}
func (r ContrastReport) MarshalJSON() ([]byte, error) {
	colors := []any{}
	for _, c := range r.Colors {
		colors = append(colors, c)
	}
	pairs := []any{}
	for _, p := range r.Pairs {
		pairs = append(pairs, p)
	}
	return orderedjson.Marshal(brandObject("ink", r.Ink, "colors", colors, "pairs", pairs))
}
func InkOf(m BrandModel) InkRef {
	for _, want := range []string{"ink", "text"} {
		for _, c := range m.Colors {
			if c.Name == want {
				name := c.Name
				return InkRef{&name, c.Hex}
			}
		}
	}
	best := math.Inf(1)
	r := InkRef{nil, "#000000"}
	for _, c := range m.Colors {
		if l, ok := Luminance(c.Hex); ok && l < best {
			best = l
			name := c.Name
			r = InkRef{&name, c.Hex}
		}
	}
	return r
}
func Report(m BrandModel) ContrastReport {
	r := ContrastReport{Ink: InkOf(m), Colors: []ColorContrast{}, Pairs: []PairContrast{}}
	ratioOrOne := func(a, b string) float64 {
		if r, ok := Ratio(a, b); ok {
			return r
		}
		return 1
	}
	for _, c := range m.Colors {
		white, ink := ratioOrOne(c.Hex, White), ratioOrOne(c.Hex, r.Ink.Hex)
		r.Colors = append(r.Colors, ColorContrast{c.Name, c.Hex, white, ink, Level(white), Level(ink)})
	}
	for i, a := range m.Colors {
		for _, b := range m.Colors[i+1:] {
			if len(r.Pairs) >= maxContrastPairs {
				return r
			}
			ratio := ratioOrOne(a.Hex, b.Hex)
			r.Pairs = append(r.Pairs, PairContrast{a.Name, b.Name, ratio, Level(ratio)})
		}
	}
	return r
}
func Warnings(r ContrastReport) []string {
	out := []string{}
	for _, c := range r.Colors {
		if c.OnWhite < 3 && c.OnInk < 3 && (r.Ink.Name == nil || c.Name != *r.Ink.Name) {
			out = append(out, fmt.Sprintf("color.%s (%s) is below 3:1 on both white (%.1f) and ink (%.1f) — don't use it for text or icons", c.Name, c.Hex, c.OnWhite, c.OnInk))
		}
	}
	return out
}
