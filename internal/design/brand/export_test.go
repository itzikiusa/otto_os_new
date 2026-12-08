package brand

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func sourceExportKit() BrandModel {
	return FromBytes([]byte(`{"$schema":"otto-brand/1","name":"Acme */ Brand","color":{"primary":{"$value":"#5B3DF5","$description":"CTAs"},"surfaceAlt":{"$value":"#F6F4FF"}},"font":{"display":{"$value":"\"Inter\", system-ui, sans-serif","weights":[800]},"body":{"$value":"system-ui"}},"type":{"display":{"size":64,"line":72,"weight":800},"body":{"size":17,"line":28,"weight":400}},"radius":{"card":{"$value":14}},"space":{"md":{"$value":16},"half":{"$value":2.5}},"logos":[{"name":"Acme","kind":"full","asset":"otto://design/L1"}],"voice":{"summary":"Warm."}}`))
}
func TestSourceCSSContractNames(t *testing.T) {
	s := Export(sourceExportKit(), ExportCSS)
	if !strings.HasPrefix(s, "/* Acme * / Brand") || !strings.Contains(s, ":root {") || !strings.HasSuffix(strings.TrimSpace(s), "}") {
		t.Fatal(s)
	}
	for _, line := range []string{"  --brand-color-primary: #5B3DF5;", "  --brand-color-surface-alt: #F6F4FF;", "  --brand-font-display: \"Inter\", system-ui, sans-serif;", "  --brand-type-display-size: 64px;", "  --brand-type-display-line: 72px;", "  --brand-type-display-weight: 800;", "  --brand-radius-card: 14px;", "  --brand-space-md: 16px;", "  --brand-space-half: 2.5px;"} {
		if !strings.Contains(s, line) {
			t.Fatal(line, s)
		}
	}
}
func TestSourceTailwindNamespaces(t *testing.T) {
	s := Export(sourceExportKit(), ExportTailwind)
	if !strings.Contains(s, "@theme {") {
		t.Fatal(s)
	}
	for _, line := range []string{"  --color-primary: #5B3DF5;", "  --color-surface-alt: #F6F4FF;", "  --font-display: \"Inter\", system-ui, sans-serif;", "  --text-display: 64px;", "  --text-display--line-height: 72px;", "  --text-display--font-weight: 800;", "  --radius-card: 14px;", "  --spacing-md: 16px;"} {
		if !strings.Contains(s, line) {
			t.Fatal(line, s)
		}
	}
}
func TestSourceDTCGTypedAndExtensions(t *testing.T) {
	s := Export(sourceExportKit(), ExportDTCG)
	var v map[string]any
	if e := json.Unmarshal([]byte(s), &v); e != nil {
		t.Fatal(e, s)
	}
	at := func(path ...string) any {
		var x any = v
		for _, k := range path {
			x = x.(map[string]any)[k]
		}
		return x
	}
	for _, r := range []struct {
		p []string
		v any
	}{{[]string{"color", "$type"}, "color"}, {[]string{"color", "primary", "$value"}, "#5B3DF5"}, {[]string{"color", "primary", "$description"}, "CTAs"}, {[]string{"font", "$type"}, "fontFamily"}, {[]string{"font", "display", "$value"}, []any{"Inter", "system-ui", "sans-serif"}}, {[]string{"type", "display", "$value", "fontFamily"}, "{font.display}"}, {[]string{"type", "body", "$value", "fontFamily"}, "{font.body}"}, {[]string{"type", "display", "$value", "fontSize"}, map[string]any{"value": float64(64), "unit": "px"}}, {[]string{"type", "display", "$value", "lineHeight"}, 1.125}, {[]string{"radius", "$type"}, "dimension"}, {[]string{"radius", "card", "$value"}, map[string]any{"value": float64(14), "unit": "px"}}, {[]string{"space", "half", "$value", "value"}, 2.5}, {[]string{"$extensions", "dev.otto.brand", "schema"}, "otto-brand/1"}, {[]string{"$extensions", "dev.otto.brand", "voice", "summary"}, "Warm."}} {
		if !reflect.DeepEqual(at(r.p...), r.v) {
			t.Fatal(r.p, at(r.p...), r.v)
		}
	}
	ext := at("$extensions", "dev.otto.brand").(map[string]any)
	if ext["logos"].([]any)[0].(map[string]any)["asset"] != "otto://design/L1" {
		t.Fatal(ext)
	}
}
func TestSourceEmptyKitValidBlocks(t *testing.T) {
	if !strings.Contains(Export(BrandModel{}, ExportCSS), ":root {\n}") || !strings.Contains(Export(BrandModel{}, ExportTailwind), "@theme {\n}") {
		t.Fatal("empty block")
	}
	want := "{\n  \"$extensions\": {\n    \"dev.otto.brand\": {\n      \"schema\": \"otto-brand/1\",\n      \"name\": \"\"\n    }\n  }\n}\n"
	if s := Export(BrandModel{}, ExportDTCG); s != want {
		t.Fatal(s)
	}
}
func TestSourceFormatsSlugsAndStack(t *testing.T) {
	for _, v := range []struct {
		s string
		f ExportFormat
	}{{"CSS", ExportCSS}, {"json", ExportDTCG}, {"  TaIlWiNd\n", ExportTailwind}} {
		f, ok := ParseExportFormat(v.s)
		if !ok || f != v.f {
			t.Fatal(v, f, ok)
		}
	}
	if _, ok := ParseExportFormat("scss"); ok {
		t.Fatal("scss")
	}
	if ExportDTCG.MIME() != "application/json" || ExportCSS.MIME() != "text/css; charset=utf-8" || ExportTailwind.FileName("acme") != "acme.theme.css" || ExportCSS.FileName("x") != "x.tokens.css" || ExportDTCG.FileName("x") != "x.tokens.json" {
		t.Fatal("metadata")
	}
	if Slug("Acme Brand Kit!") != "acme-brand-kit" || Slug("  —  ") != "brand" || len(Slug(strings.Repeat("a", 90))) != 60 {
		t.Fatal("slug")
	}
	if !reflect.DeepEqual(splitStack("'SF Pro', , system-ui"), []any{"SF Pro", "system-ui"}) {
		t.Fatal("stack")
	}
}
func TestDTCGSourceInsertionAndFloatKinds(t *testing.T) {
	m := BrandModel{Name: " <&>\u2028", Types: []TypeTok{{Name: "body", Size: 3.0001, Line: 6, Weight: 400}}, Space: []PxTok{{Name: "negativeZero", PX: 0}}}
	s := Export(m, ExportDTCG)
	for _, part := range []string{`"value": 3.0`, `"lineHeight": 2.0`, `"letterSpacing": {`, `"value": 0`, `"$description": " <&> "`} {
		if !strings.Contains(s, part) {
			t.Fatal(part, s)
		}
	}
	if strings.Index(s, `"$description"`) > strings.Index(s, `"type"`) {
		t.Fatal(s)
	}
}
