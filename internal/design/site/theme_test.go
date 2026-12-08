package site

import (
	"otto/internal/orderedjson"
	"strings"
	"testing"
)

func themeKit(t *testing.T) any {
	t.Helper()
	v, e := orderedjson.Decode([]byte(`{"$schema":"otto-brand/1","name":"Teal","color":{"primary":{"$value":"#0F766E"},"accent":{"$value":"#F59E0B"},"ink":{"$value":"#0B1220"},"surface":{"$value":"#FFFFFF"},"surfaceAlt":{"$value":"#ECFDF5"}},"font":{"display":{"$value":"\"Clash Display\", system-ui"}},"type":{"display":{"size":64,"line":72,"weight":800}},"radius":{"md":{"$value":14}},"space":{"m":{"$value":16}},"voice":{"summary":"Warm"}}`))
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func TestSourceV1KitBecomesBrandVarsAndBoundSlots(t *testing.T) {
	theme := ThemeFromKit(themeKit(t))
	css := theme.CSS()
	if !strings.HasPrefix(css, ".os-site {\n  --brand-color-primary: #0F766E;") {
		t.Fatal(css)
	}
	for _, s := range []string{"--brand-color-surface-alt: #ECFDF5;", "--brand-font-display: \"Clash Display\", system-ui;", "--brand-type-display-size: 64px;", "--brand-radius-md: 14px;", "--brand-space-m: 16px;", "--os-primary: var(--brand-color-primary);", "--os-surface-alt: var(--brand-color-surface-alt);", "--os-radius: var(--brand-radius-md);", "--os-font-body: Inter,"} {
		if !strings.Contains(css, s) {
			t.Fatal(s, css)
		}
	}
	if strings.Contains(css, "voice") || theme.Primary != "#0F766E" || theme.Paper != "#FFFFFF" || theme.Night != "#0B1220" {
		t.Fatal(theme)
	}
}
func TestSourceDefaultAndLegacyThemes(t *testing.T) {
	theme := ThemeFromKit(nil)
	if len(theme.Tokens) != 0 || theme.Primary != DefaultPrimary || theme.SurfaceAlt != DefaultSurfaceAlt || !strings.Contains(theme.CSS(), "--os-primary: #5B3DF5;") {
		t.Fatal(theme)
	}
	v, e := orderedjson.Decode([]byte(`{"type":"otto-brand","version":1,"typography":{"display":{"$value":{"fontFamily":"Georgia"}}},"radius":{"card":{"$value":"20px"}}}`))
	if e != nil {
		t.Fatal(e)
	}
	css := ThemeFromKit(v).CSS()
	if !strings.Contains(css, "--brand-font-display: Georgia;") || !strings.Contains(css, "--os-radius: var(--brand-radius-card);") {
		t.Fatal(css)
	}
}
func TestSourceBackgroundVariablesAndTone(t *testing.T) {
	theme := ThemeFromKit(themeKit(t))
	b := theme.Background("token:color.surfaceAlt")
	if b.CSS == nil || *b.CSS != "var(--brand-color-surface-alt)" || b.Tone != "light" || theme.Background("token:color.ink").Tone != "dark" {
		t.Fatal(b)
	}
	g := theme.Background("gradient:ink")
	if g.Preset == nil || *g.Preset != "ink" || g.Tone != "dark" {
		t.Fatal(g)
	}
	if v := theme.Background("#FFD166").CSS; v == nil || *v != "#FFD166" {
		t.Fatal(v)
	}
	if theme.Background("token:color.nope").CSS != nil || theme.Background("").CSS != nil {
		t.Fatal("bad background fallback")
	}
}
func TestSourceColourMathAndSanitizing(t *testing.T) {
	if v := Contrast("#000", "#fff"); v == nil || *v != 21 {
		t.Fatal(v)
	}
	if v := ParseColor("rgb(10, 20, 30)"); v == nil || *v != ([3]float64{10, 20, 30}) {
		t.Fatal(v)
	}
	if ParseColor("#12345") != nil || Mix("#ffffff", "#000000", 0.5) != "#808080" || CSSValue("red; } body { x: y") != "red  body  x: y" || TokenSlug("surfaceAlt") != "surface-alt" || TokenSlug("Surface  Alt!") != "surface-alt" {
		t.Fatal("source color/CSS helpers")
	}
}
