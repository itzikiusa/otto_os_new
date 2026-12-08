package product

import (
	"encoding/json"
	"errors"
	"otto/internal/core"
	"otto/internal/designhall"
	"otto/internal/orderedjson"
	"strings"
	"testing"
)

func TestSourceDesignEveryVariantIsRegistryEntry(t *testing.T) {
	for _, tc := range []struct {
		f          DesignFormat
		mime, file string
	}{{DesignHTML, "text/html", "design.html"}, {DesignMermaid, "text/vnd.mermaid", "design.mmd"}, {DesignExcalidraw, "application/vnd.excalidraw+json", "design.excalidraw"}, {DesignScene3D, "application/vnd.otto.scene3d+json", "scene.json"}} {
		if tc.f.Spec().Name != tc.f.String() {
			t.Fatal("registry identity", tc)
		}
		if tc.f.MIME() != tc.mime || tc.f.FileName() != tc.file {
			t.Fatal("registry metadata", tc)
		}
		if got, ok := DesignFormatFromMIME(tc.mime); !ok || got != tc.f {
			t.Fatal(got, ok)
		}
	}
}
func TestSourceDesignParsesFourFormatsCaseInsensitively(t *testing.T) {
	if f, e := ParseDesignFormat("html"); e != nil || f != DesignHTML {
		t.Fatal(f, e)
	}
	if f, e := ParseDesignFormat(" Mermaid "); e != nil || f != DesignMermaid {
		t.Fatal(f, e)
	}
	if f, e := ParseDesignFormat("EXCALIDRAW"); e != nil || f != DesignExcalidraw {
		t.Fatal(f, e)
	}
	if f, e := ParseDesignFormat("scene3d"); e != nil || f != DesignScene3D {
		t.Fatal(f, e)
	}
}
func TestSourceDesignUnknownFormatIsInvalidNotHTML(t *testing.T) {
	for _, bad := range []string{"weird", "svg", "python", "", "  "} {
		_, e := ParseDesignFormat(bad)
		var ce core.Error
		if !errors.As(e, &ce) || ce.Kind != core.Invalid {
			t.Fatal(bad, e)
		}
	}
	if f, e := ParseDesignOrDefault(nil, DesignHTML); e != nil || f != DesignHTML {
		t.Fatal(f, e)
	}
	if f, e := ParseDesignOrDefault(ptr("  "), DesignMermaid); e != nil || f != DesignMermaid {
		t.Fatal(f, e)
	}
	if _, e := ParseDesignOrDefault(ptr("other"), DesignHTML); e == nil {
		t.Fatal("unknown silently defaulted")
	}
}
func TestSourceDesignMIMEExtensionsAndNamesConsistent(t *testing.T) {
	for _, f := range DesignFormats() {
		if got, ok := DesignFormatFromMIME(f.MIME()); !ok || got != f {
			t.Fatal(f)
		}
		if !strings.HasSuffix(f.FileName(), f.Extension()) {
			t.Fatal(f)
		}
		if !strings.HasSuffix(f.Title(), f.Extension()) {
			t.Fatal(f)
		}
		if got, e := ParseDesignFormat(f.String()); e != nil || got != f {
			t.Fatal(got, e)
		}
		if raw, e := json.Marshal(f); e != nil || string(raw) != `"`+f.String()+`"` {
			t.Fatal(string(raw), e)
		}
	}
	if _, ok := DesignFormatFromMIME("image/png"); ok {
		t.Fatal("binary image became editable")
	}
	if DesignExcalidraw.MIME() != "application/vnd.excalidraw+json" {
		t.Fatal(DesignExcalidraw.MIME())
	}
	if DesignScene3D.MIME() != "application/vnd.otto.scene3d+json" {
		t.Fatal(DesignScene3D.MIME())
	}
	if DesignScene3D.Extension() != ".json" {
		t.Fatal(DesignScene3D.Extension())
	}
	if DesignExcalidraw.Extension() != ".excalidraw" {
		t.Fatal(DesignExcalidraw.Extension())
	}
}
func TestSourceDesignStubsRenderBeforeAgentCommits(t *testing.T) {
	if !strings.Contains(DesignHTML.BaseStub("T<x>"), "<!doctype html>") {
		t.Fatal("doctype")
	}
	if !strings.Contains(DesignHTML.BaseStub("T<x>"), "T&lt;x&gt;") {
		t.Fatal("escape")
	}
	if !strings.HasPrefix(DesignMermaid.BaseStub("T"), "flowchart") {
		t.Fatal("mermaid")
	}
	var board map[string]any
	if e := json.Unmarshal([]byte(DesignExcalidraw.BaseStub("T")), &board); e != nil {
		t.Fatal(e)
	}
	if board["type"] != "excalidraw" {
		t.Fatal(board)
	}
	scene, e := orderedjson.Decode([]byte(DesignScene3D.BaseStub("T")))
	if e != nil {
		t.Fatal(e)
	}
	obj := scene.(*orderedjson.Object)
	if v, _ := obj.Get("type"); v != "otto-scene3d" {
		t.Fatal(v)
	}
	if _, e := designhall.ValidateScene3D(scene); e != nil {
		t.Fatal(e)
	}
}
func TestSourceDesignLegacyFormatsKeepMockupKind(t *testing.T) {
	if DesignHTML.AttachmentKind() != "mockup" {
		t.Fatal(DesignHTML.AttachmentKind())
	}
	if DesignMermaid.AttachmentKind() != "mockup" {
		t.Fatal(DesignMermaid.AttachmentKind())
	}
	if DesignExcalidraw.AttachmentKind() != "design" {
		t.Fatal(DesignExcalidraw.AttachmentKind())
	}
	if DesignScene3D.AttachmentKind() != "design" {
		t.Fatal(DesignScene3D.AttachmentKind())
	}
}
func TestDesignSerdeWireIsStrictAndParserErrorKeepsASCIIOnlyLower(t *testing.T) {
	var f DesignFormat
	if e := json.Unmarshal([]byte(`"HTML"`), &f); e == nil {
		t.Fatal("serde accepted parser-only case folding")
	}
	if e := json.Unmarshal([]byte(`"html"`), &f); e != nil || f != DesignHTML {
		t.Fatal(f, e)
	}
	if e := json.Unmarshal([]byte(`{"html":null}`), &f); e != nil || f != DesignHTML {
		t.Fatal("source unit-variant map", f, e)
	}
	if e := json.Unmarshal([]byte(`null`), &f); e == nil {
		t.Fatal("null enum accepted")
	}
	_, e := ParseDesignFormat(" İX ")
	if e == nil || !strings.Contains(e.Error(), `"İx"`) {
		t.Fatal(e)
	}
	if DesignExcalidraw.FenceLanguage() != "json" || DesignScene3D.DefaultGroup() != "3D" || DesignMermaid.FenceLanguage() != "mermaid" || DesignHTML.DefaultGroup() != "Screens" {
		t.Fatal("source group/fence metadata")
	}
}
