// Package brandcontrast computes the Design Hall brand impact contrast report.
package brandcontrast

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

const White = "#FFFFFF"
const maxContrastPairs = 2100

func Luminance(hex string) (float64, bool) {
	normalized := normalizeHex(hex)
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

// Color is a token in kit order, after the host parses the brand document.
type Color struct {
	Name string
	Hex  string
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

func InkOf(colors []Color) InkRef {
	for _, want := range []string{"ink", "text"} {
		for _, c := range colors {
			if c.Name == want {
				name := c.Name
				return InkRef{&name, c.Hex}
			}
		}
	}
	best := math.Inf(1)
	r := InkRef{nil, "#000000"}
	for _, c := range colors {
		if l, ok := Luminance(c.Hex); ok && l < best {
			best = l
			name := c.Name
			r = InkRef{&name, c.Hex}
		}
	}
	return r
}

func Report(colors []Color) ContrastReport {
	r := ContrastReport{Ink: InkOf(colors), Colors: []ColorContrast{}, Pairs: []PairContrast{}}
	ratioOrOne := func(a, b string) float64 {
		if r, ok := Ratio(a, b); ok {
			return r
		}
		return 1
	}
	for _, c := range colors {
		white, ink := ratioOrOne(c.Hex, White), ratioOrOne(c.Hex, r.Ink.Hex)
		r.Colors = append(r.Colors, ColorContrast{c.Name, c.Hex, white, ink, Level(white), Level(ink)})
	}
	for i, a := range colors {
		for _, b := range colors[i+1:] {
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

func normalizeHex(s string) *string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "#") {
		return nil
	}
	h := s[1:]
	if len(h) != 3 && len(h) != 6 && len(h) != 8 {
		return nil
	}
	for _, b := range []byte(h) {
		if !(b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F' || b >= '0' && b <= '9') {
			return nil
		}
	}
	if len(h) == 3 {
		h = string([]byte{h[0], h[0], h[1], h[1], h[2], h[2]})
	}
	out := "#" + strings.ToUpper(h)
	return &out
}
