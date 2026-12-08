package brand

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"
)

func TestSourceContrastKnownRatios(t *testing.T) {
	for _, v := range []struct {
		a, b  string
		ratio float64
	}{{"#000000", "#FFFFFF", 21}, {"#fff", "#FFFFFF", 1}} {
		r, ok := Ratio(v.a, v.b)
		if !ok || r != v.ratio {
			t.Fatal(v, r, ok)
		}
	}
	r, ok := Ratio("#5B3DF5", White)
	if !ok || r < 6 || r >= 6.3 {
		t.Fatal(r)
	}
	r, ok = Ratio("#FFB547", White)
	if !ok || r >= 3 {
		t.Fatal(r)
	}
	if _, ok = Ratio("red", White); ok {
		t.Fatal("invalid accepted")
	}
	a, _ := Ratio("#777777", White)
	b, _ := Ratio(White, "#777777")
	if a != b {
		t.Fatal(a, b)
	}
}
func TestSourceContrastLevels(t *testing.T) {
	for _, v := range []struct {
		r float64
		s string
	}{{21, "AAA"}, {4.5, "AA"}, {3.2, "AA-large"}, {1.8, "fail"}, {7, "AAA"}, {3, "AA-large"}, {math.NaN(), "fail"}} {
		if Level(v.r) != v.s {
			t.Fatal(v)
		}
	}
}
func TestSourceContrastCoversWhiteInkAndEveryPair(t *testing.T) {
	m := FromBytes([]byte(`{"color":{"primary":{"$value":"#5B3DF5"},"accent":{"$value":"#FFB547"},"ink":{"$value":"#14122B"},"surface":{"$value":"#FFFFFF"}}}`))
	r := Report(m)
	if r.Ink.Name == nil || *r.Ink.Name != "ink" || len(r.Colors) != 4 || len(r.Pairs) != 6 {
		t.Fatal(r)
	}
	for _, c := range r.Colors {
		if c.Name == "accent" && (c.WhiteLevel != "fail" || c.OnInk <= 7) {
			t.Fatal(c)
		}
		if c.Name == "ink" && c.OnInk != 1 {
			t.Fatal(c)
		}
	}
	if len(Warnings(r)) != 0 {
		t.Fatal(Warnings(r))
	}
	if r.Pairs[0].A != "primary" || r.Pairs[0].B != "accent" {
		t.Fatal(r.Pairs)
	}
}
func TestSourceInkFallbacks(t *testing.T) {
	m := FromBytes([]byte(`{"color":{"a":{"$value":"#777777"},"b":{"$value":"#222222"}}}`))
	if *InkOf(m).Name != "b" {
		t.Fatal(InkOf(m))
	}
	r := InkOf(BrandModel{})
	if r.Name != nil || r.Hex != "#000000" {
		t.Fatal(r)
	}
}
func TestSourceMidGreyWarnings(t *testing.T) {
	m := FromBytes([]byte(`{"color":{"ink":{"$value":"#595959"},"mid":{"$value":"#9A9A9A"}}}`))
	w := Warnings(Report(m))
	if len(w) != 1 || !strings.Contains(w[0], "color.mid") {
		t.Fatal(w)
	}
	if w[0] != "color.mid (#9A9A9A) is below 3:1 on both white (2.8) and ink (2.5) — don't use it for text or icons" {
		t.Fatal(w)
	}
}
func TestContrastSourceWireFloatKindsAndOrdering(t *testing.T) {
	m := BrandModel{Colors: []ColorTok{{Name: "a", Hex: "#000000"}, {Name: "b", Hex: "#FFFFFF"}}}
	raw, e := json.Marshal(Report(m))
	if e != nil {
		t.Fatal(e)
	}
	want := `{"ink":{"name":"a","hex":"#000000"},"colors":[{"name":"a","hex":"#000000","on_white":21.0,"on_ink":1.0,"white_level":"AAA","ink_level":"fail"},{"name":"b","hex":"#FFFFFF","on_white":1.0,"on_ink":21.0,"white_level":"fail","ink_level":"AAA"}],"pairs":[{"a":"a","b":"b","ratio":21.0,"level":"AAA"}]}`
	if string(raw) != want {
		t.Fatalf("%s", raw)
	}
	raw, e = json.Marshal(Report(BrandModel{}))
	if e != nil || string(raw) != `{"ink":{"name":null,"hex":"#000000"},"colors":[],"pairs":[]}` {
		t.Fatal(string(raw), e)
	}
}
func TestContrastLimitsAlphaInvalidAndStableInkTie(t *testing.T) {
	a, _ := Luminance("#FFFFFF00")
	b, _ := Luminance("#FFFFFF")
	if a != b {
		t.Fatal(a, b)
	}
	m := BrandModel{Colors: []ColorTok{{Name: "a", Hex: "#222222"}, {Name: "b", Hex: "#222222"}}}
	if *InkOf(m).Name != "a" {
		t.Fatal(InkOf(m))
	}
	m.Colors = append(m.Colors, ColorTok{Name: "ink", Hex: "invalid"})
	if *InkOf(m).Name != "ink" || Report(m).Colors[0].OnInk != 1 {
		t.Fatal(Report(m))
	}
	m = BrandModel{}
	for i := 0; i < 70; i++ {
		m.Colors = append(m.Colors, ColorTok{Name: fmt.Sprint(i), Hex: "#000000"})
	}
	if len(Report(m).Pairs) != 2100 {
		t.Fatal(len(Report(m).Pairs))
	}
}
