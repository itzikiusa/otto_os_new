package brand

import (
	"encoding/json"
	"otto/internal/designhall"
	"otto/internal/orderedjson"
	"strings"
	"testing"
)

func kit(t *testing.T, raw string) any {
	t.Helper()
	v, e := orderedjson.Decode([]byte(raw))
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func TestSourceModelNormalizesAndFlattens(t *testing.T) {
	m := FromValue(kit(t, `{"$schema":"otto-brand/1","name":"Acme","color":{"primary":{"$value":"#5b3df5","$description":"CTAs"},"accent":{"$value":"#FFB547"},"ink":{"$value":"#14122B"},"surfaceAlt":{"$value":"#fff","$type":"color"}},"font":{"display":{"$value":"\"Inter\", system-ui, sans-serif","weights":[700,800]}},"type":{"display":{"size":64,"line":72,"weight":800},"body":{"size":17,"line":28,"weight":400}},"radius":{"card":{"$value":14},"pill":{"$value":999}},"space":{"4":{"$value":16}},"logos":[{"name":"Acme","kind":"full","asset":"otto://design/LOGO1"},{"name":"Mark","kind":"mark"}],"voice":{"summary":"Warm","do":["Join free"],"dont":["Submit"]},"imagery":{"summary":"Product renders"}}`))
	if m.Name != "Acme" || m.Colors[0].Hex != "#5B3DF5" || m.Colors[0].Description == nil || *m.Colors[0].Description != "CTAs" || m.Colors[3].Hex != "#FFFFFF" {
		t.Fatal(m)
	}
	flat := m.Flat()
	for k, w := range map[string]string{"type.display": "64/72/800", "radius.card": "14px", "space.4": "16px", "font.display": "\"Inter\", system-ui, sans-serif"} {
		if flat[k] != w {
			t.Fatal(k, flat[k], w)
		}
	}
	if len(m.Logos) != 2 || m.Logos[0].Asset == nil || *m.Logos[0].Asset != "otto://design/LOGO1" || m.Logos[1].Asset != nil || m.Voice == nil || m.Imagery == nil {
		t.Fatal(m)
	}
}
func TestSourceModelSkipsWhatDoesNotValidate(t *testing.T) {
	m := FromValue(kit(t, `{"color":{"ok":{"$value":"#000"},"bad":{"$value":"red"}},"font":{"heading":{"$value":"Inter"},"body":{"$value":"Inter;}"}},"type":"otto-brand","radius":{"r":{"$value":"8px"}}}`))
	if len(m.Colors) != 1 || len(m.Fonts) != 1 || m.Fonts[0].Stack != "Inter" || len(m.Types) != 0 || len(m.Radius) != 0 {
		t.Fatal(m)
	}
	empty := FromBytes([]byte("not json"))
	a, _ := json.Marshal(empty)
	b, _ := json.Marshal(BrandModel{})
	if string(a) != string(b) {
		t.Fatal(empty)
	}
}
func TestSourceCSSNamesAndFontRoles(t *testing.T) {
	for k, w := range map[string]string{"primaryColor": "primary-color", "surface_alt": "surface-alt", "XMLName": "xmlname", "h1": "h1"} {
		if CSSIdent(k) != w {
			t.Fatal(k, CSSIdent(k), w)
		}
	}
	if CSSVar("color", "surfaceAlt") != "--brand-color-surface-alt" {
		t.Fatal(CSSVar("color", "surfaceAlt"))
	}
	for k, w := range map[string]string{"display": "display", "H2": "display", "codeBlock": "mono", "body": "body", "h10": "body"} {
		if FontRoleForStyle(k) != w {
			t.Fatal(k, FontRoleForStyle(k))
		}
	}
}

func TestSourceCSSVariablesExpandTypeStylesAndHelpers(t *testing.T) {
	m := FromValue(kit(t, `{"color":{"primary":{"$value":"#5b3df5"},"surfaceAlt":{"$value":"#fff"}},"type":{"display":{"size":64,"line":72,"weight":800}},"radius":{"card":{"$value":14}},"space":{"4":{"$value":16}}}`))
	vars := map[string]string{}
	for _, p := range m.CSSVars() {
		vars[p.Name] = p.Value
	}
	for k, w := range map[string]string{"--brand-color-primary": "#5B3DF5", "--brand-color-surface-alt": "#FFFFFF", "--brand-type-display-size": "64px", "--brand-type-display-line": "72px", "--brand-type-display-weight": "800", "--brand-radius-card": "14px", "--brand-space-4": "16px"} {
		if vars[k] != w {
			t.Fatal(k, vars[k], w)
		}
	}
	for k, w := range map[string]string{"XL": "xl", "brandBG2": "brand-bg2"} {
		if CSSIdent(k) != w {
			t.Fatal(k, CSSIdent(k))
		}
	}
	for _, c := range []struct {
		n float64
		w string
	}{{16, "16"}, {1.5, "1.5"}, {1.0 / 3, "0.333"}} {
		if FmtNum(c.n) != c.w {
			t.Fatal(c, FmtNum(c.n))
		}
	}
}

func TestSourceReusedBrandURIAndColorHelpers(t *testing.T) {
	for _, c := range []struct {
		raw, want string
		valid     bool
	}{{"#abc", "#AABBCC", true}, {"#11223344", "#11223344", true}, {"#12345", "", false}, {"red", "", false}} {
		v := designhall.NormalizeHex(c.raw)
		if (v != nil) != c.valid || v != nil && *v != c.want {
			t.Fatal(c, v)
		}
	}
	if !designhall.ValidTokenName("4") || !designhall.ValidTokenName("surface-alt") || designhall.ValidTokenName("-x") || designhall.ValidTokenName("") || designhall.ValidTokenName("a.b") {
		t.Fatal("token names")
	}
	if !designhall.ValidBrandAsset("blob:"+strings.Repeat("a", 64)) || designhall.ValidBrandAsset("blob:xyz") || designhall.ValidBrandAsset("otto://design/@bad") {
		t.Fatal("brand asset")
	}
}
