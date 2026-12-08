package designhall

import (
	"bytes"
	"fmt"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"unicode/utf8"
)

const MaxContentBytes = 25 * 1024 * 1024
const MaxEventContent = 64 * 1024

type Encoding uint8

const (
	EncodingText Encoding = iota
	EncodingJSON
	EncodingBinary
)

type FormatSpec struct {
	Name, MIME, FileName, Studio string
	Encoding                     Encoding
}

var formatSpecs = []FormatSpec{
	{"html", "text/html", "design.html", "frames", EncodingText},
	{"mermaid", "text/vnd.mermaid", "design.mmd", "whiteboard", EncodingText},
	{"d2", "text/vnd.d2", "design.d2", "whiteboard", EncodingText},
	{"excalidraw", "application/vnd.excalidraw+json", "design.excalidraw", "whiteboard", EncodingJSON},
	{"scene3d", "application/vnd.otto.scene3d+json", "scene.json", "3d", EncodingJSON},
	{"otto-canvas", "application/vnd.otto.canvas+json", "canvas.json", "whiteboard", EncodingJSON},
	{"otto-site", "application/vnd.otto.site+json", "site.json", "site", EncodingJSON},
	{"otto-layout", "application/vnd.otto.layout+json", "layout.json", "frames", EncodingJSON},
	{"otto-brand", "application/vnd.otto.brand+json", "brand.json", "brand", EncodingJSON},
	{"otto-exhibit", "application/vnd.otto.exhibit+json", "exhibit.json", "spatial", EncodingJSON},
	{"svg", "image/svg+xml", "image.svg", "graphics", EncodingText},
	{"png", "image/png", "image.png", "graphics", EncodingBinary},
	{"jpeg", "image/jpeg", "image.jpg", "graphics", EncodingBinary},
	{"gif", "image/gif", "image.gif", "graphics", EncodingBinary},
	{"webp", "image/webp", "image.webp", "graphics", EncodingBinary},
	{"pdf", "application/pdf", "document.pdf", "graphics", EncodingBinary},
	{"glb", "model/gltf-binary", "model.glb", "3d", EncodingBinary},
	{"gltf", "model/gltf+json", "model.gltf", "3d", EncodingJSON},
}

func FormatSpecs() []FormatSpec { return append([]FormatSpec(nil), formatSpecs...) }
func Spec(name string) *FormatSpec {
	for _, s := range formatSpecs {
		if s.Name == name {
			return &s
		}
	}
	return nil
}
func SpecFromMIME(mime string) *FormatSpec {
	for _, s := range formatSpecs {
		if s.MIME == mime {
			return &s
		}
	}
	return nil
}
func ValidStudio(s string) bool {
	return inStrings(s, []string{"frames", "graphics", "site", "3d", "whiteboard", "brand", "spatial"})
}
func invalidContent(s string) error { return core.Error{Kind: core.Invalid, Detail: s} }
func ValidateContent(spec FormatSpec, b []byte) error {
	if len(b) > MaxContentBytes {
		return core.Error{Kind: core.PayloadTooLarge, Detail: "design content exceeds the 25 MB cap"}
	}
	switch spec.Encoding {
	case EncodingText:
		if !utf8.Valid(b) {
			return invalidContent(spec.Name + " content must be UTF-8")
		}
	case EncodingJSON:
		v, e := orderedjson.Decode(b)
		if e != nil {
			return invalidContent(fmt.Sprintf("%s content is not valid JSON: %v", spec.Name, e))
		}
		if obj(v) == nil {
			return invalidContent(spec.Name + " content must be a JSON object")
		}
		if spec.Name == "otto-brand" {
			return ValidateBrand(v)
		}
		if spec.Name == "otto-site" {
			return ValidateSite(v)
		}
	case EncodingBinary:
		if len(b) == 0 {
			return invalidContent(spec.Name + " content is empty")
		}
		if !sniffBinary(spec.Name, b) {
			return invalidContent("content does not look like " + spec.Name + " (magic-byte check failed)")
		}
	}
	return nil
}
func sniffBinary(name string, b []byte) bool {
	switch name {
	case "png":
		return bytes.HasPrefix(b, []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a})
	case "jpeg":
		return bytes.HasPrefix(b, []byte{0xff, 0xd8, 0xff})
	case "gif":
		return bytes.HasPrefix(b, []byte("GIF87a")) || bytes.HasPrefix(b, []byte("GIF89a"))
	case "webp":
		return len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP"
	case "pdf":
		return bytes.HasPrefix(b, []byte("%PDF-"))
	case "glb":
		return len(b) >= 12 && string(b[:4]) == "glTF"
	}
	return false
}
func DefaultContent(s FormatSpec) []byte {
	switch s.Name {
	case "html":
		return []byte("<!doctype html>\n<html>\n<head><meta charset=\"utf-8\"></head>\n<body></body>\n</html>\n")
	case "mermaid":
		return []byte("flowchart TD\n")
	case "d2":
		return []byte{}
	case "svg":
		return []byte("<svg xmlns=\"http://www.w3.org/2000/svg\" width=\"800\" height=\"600\"></svg>\n")
	case "excalidraw":
		return []byte(`{"type":"excalidraw","version":2,"elements":[],"appState":{},"files":{}}`)
	case "scene3d":
		return []byte(`{"type":"otto-scene3d","version":1,"objects":[],"lights":[],"groups":[]}`)
	case "otto-canvas":
		return []byte(`{"type":"otto-canvas","version":1,"format":"mermaid","source":""}`)
	case "otto-brand":
		return DefaultBrandContent("Brand kit")
	case "gltf":
		return nil
	default:
		if s.Encoding == EncodingJSON {
			o := orderedjson.New()
			o.Set("type", s.Name)
			o.Set("version", 1)
			b, _ := orderedjson.Marshal(o)
			return b
		}
		return nil
	}
}
func EventContent(s FormatSpec, b []byte) *string {
	if s.Encoding == EncodingBinary || len(b) > MaxEventContent || !utf8.Valid(b) {
		return nil
	}
	v := string(b)
	return &v
}
