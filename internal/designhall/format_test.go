package designhall

import (
	"errors"
	"fmt"
	"os"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"strings"
	"testing"
)

func TestFormatEveryFormatUniqueAndHomed(t *testing.T) {
	names, mimes := map[string]bool{}, map[string]bool{}
	for _, s := range FormatSpecs() {
		if names[s.Name] || mimes[s.MIME] || !ValidStudio(s.Studio) {
			t.Fatal(s)
		}
		names[s.Name] = true
		mimes[s.MIME] = true
	}
	if len(names) != 18 || SpecFromMIME("model/gltf-binary").Name != "glb" || Spec("scene3d").Studio != "3d" {
		t.Fatal(names)
	}
}
func TestFormatValidateChecksShape(t *testing.T) {
	for _, c := range []struct {
		format string
		b      []byte
		valid  bool
	}{{"html", []byte("<p>hi</p>"), true}, {"html", []byte{0xff, 0xfe}, false}, {"excalidraw", []byte(`{"elements":[]}`), true}, {"excalidraw", []byte(`[1,2]`), false}, {"excalidraw", []byte(`{nope`), false}, {"png", []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0}, true}, {"png", []byte("GIF89a"), false}, {"png", nil, false}} {
		if e := ValidateContent(*Spec(c.format), c.b); (e == nil) != c.valid {
			t.Errorf("%s %x: %v", c.format, c.b, e)
		}
	}
	e := ValidateContent(*Spec("html"), make([]byte, 25*1024*1024+1))
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.PayloadTooLarge {
		t.Fatal(e)
	}
}
func TestFormatDefaultsValidate(t *testing.T) {
	for _, s := range FormatSpecs() {
		b := DefaultContent(s)
		if b != nil {
			if e := ValidateContent(s, b); e != nil {
				t.Errorf("%s: %v", s.Name, e)
			}
		} else if s.Encoding != EncodingBinary && s.Name != "gltf" {
			t.Fatal(s.Name)
		}
	}
}
func TestFormatEventContentBound(t *testing.T) {
	p := EventContent(*Spec("mermaid"), []byte("graph TD"))
	if p == nil || *p != "graph TD" {
		t.Fatal(p)
	}
	if EventContent(*Spec("png"), []byte("x")) != nil || EventContent(*Spec("html"), make([]byte, 65537)) != nil {
		t.Fatal("event cap")
	}
}
func parsed(t *testing.T, s string) any {
	t.Helper()
	v, e := orderedjson.Decode([]byte(s))
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func TestBrandValidatorOptionalAndDefault(t *testing.T) {
	for _, b := range []string{`{}`, `{"type":"otto-brand","version":1}`, string(DefaultBrandContent("New kit")), `{"color":{"primary":{"$value":"#5b3df5"}},"font":{"display":{"$value":"Inter","weights":[700,800]}},"type":{"body":{"size":17,"line":28,"weight":400}},"logos":[{"name":"Acme","kind":"full","asset":"otto://design/LOGO1"}],"voice":{"do":["Join free"]}}`} {
		if e := ValidateBrand(parsed(t, b)); e != nil {
			t.Error(e)
		}
	}
}
func TestBrandBadTokensReportedByPath(t *testing.T) {
	v := parsed(t, `{"$schema":"otto-brand/2","color":{"primary":{"$value":"blue"},"bad name":{"$value":"#fff"},"x":"#fff"},"font":{"heading":{"$value":"Inter"},"body":{"$value":"Inter; } body { color: red"}},"type":{"display":{"size":-1,"line":72,"weight":1200}},"radius":{"card":{"$value":"14px"}},"logos":[{"name":"","kind":"wordmark","asset":"https://example.com/logo.svg"}],"voice":{"do":"be nice"}}`)
	msgs := strings.Join(BrandIssues(v), "\n")
	for _, s := range []string{"$schema", "color.primary.$value", "color.bad name", "color.x: must be an object", "font.heading: font roles", "font.body.$value: may not contain", "type.display.size", "type.display.weight", "radius.card.$value", "logos[0].name", "logos[0].kind", "logos[0].asset", "voice.do"} {
		if !strings.Contains(msgs, s) {
			t.Error(s, msgs)
		}
	}
	e := ValidateBrand(v)
	if e == nil || !strings.Contains(e.Error(), "invalid otto-brand document") || !strings.Contains(e.Error(), "more") {
		t.Fatal(e)
	}
	if ValidateBrand(parsed(t, "[1]")) == nil || ValidateBrand(parsed(t, `{"type":3}`)) == nil {
		t.Fatal("wrong shape")
	}
}
func TestBrandTooManyTokens(t *testing.T) {
	o := orderedjson.New()
	for i := 0; i < 65; i++ {
		o.Set(fmt.Sprintf("c%d", i), parsed(t, `{"$value":"#000"}`))
	}
	root := orderedjson.New()
	root.Set("color", o)
	if !strings.Contains(strings.Join(BrandIssues(root), "\n"), "at most 64 tokens") {
		t.Fatal("token cap")
	}
}
func TestFormatStrictJSONAndBinaryEdges(t *testing.T) {
	for _, b := range []string{`{"x":1e400}`, `{"x":"\ud800"}`, `{}\u0000`} {
		if ValidateContent(*Spec("scene3d"), []byte(b)) == nil {
			t.Error(b)
		}
	}
	for _, c := range []struct {
		f  string
		b  string
		ok bool
	}{{"jpeg", "\xff\xd8\xff", true}, {"gif", "GIF87a", true}, {"gif", "GIF89a", true}, {"webp", "RIFF1234WEBP", true}, {"webp", "RIFFWEBP", false}, {"pdf", "%PDF-", true}, {"glb", "glTF12345678", true}, {"glb", "glTF", false}} {
		if e := ValidateContent(*Spec(c.f), []byte(c.b)); (e == nil) != c.ok {
			t.Error(c, e)
		}
	}
	if Spec("HTML") != nil || SpecFromMIME("TEXT/HTML") != nil {
		t.Fatal("casefold")
	}
}

func TestBrandFullOriginalAcmeDocument(t *testing.T) {
	b, e := os.ReadFile("testdata/brand-acme.json")
	if e != nil {
		t.Fatal(e)
	}
	v := parsed(t, string(b))
	if issues := BrandIssues(v); len(issues) != 0 {
		t.Fatal(issues)
	}
}
func TestBrandInvalidNestedNameStillUsesRepeatedSourceRolePrefixTrim(t *testing.T) {
	issues := strings.Join(BrandIssues(parsed(t, `{"font":{"font.display":{"$value":"Inter"}}}`)), "\n")
	if !strings.Contains(issues, "token names") || strings.Contains(issues, "font roles") {
		t.Fatal(issues)
	}
}
