package product

import (
	"encoding/json"
	"fmt"
	"otto/internal/core"
	"otto/internal/designhall"
	"otto/internal/rustdebug"
	"otto/internal/serdejson"
	"strings"
)

// DesignFormat is the Product-editable subset of the shared Design registry.
// Uploaded binaries remain attachments; an unknown format never becomes HTML.
type DesignFormat uint8

const (
	DesignHTML DesignFormat = iota + 1
	DesignMermaid
	DesignExcalidraw
	DesignScene3D
)

func DesignFormats() []DesignFormat {
	return []DesignFormat{DesignHTML, DesignMermaid, DesignExcalidraw, DesignScene3D}
}
func (f DesignFormat) String() string {
	switch f {
	case DesignHTML:
		return "html"
	case DesignMermaid:
		return "mermaid"
	case DesignExcalidraw:
		return "excalidraw"
	case DesignScene3D:
		return "scene3d"
	}
	return ""
}
func (f DesignFormat) Spec() *designhall.FormatSpec { return designhall.Spec(f.String()) }
func (f DesignFormat) MIME() string                 { return f.Spec().MIME }
func (f DesignFormat) FileName() string             { return f.Spec().FileName }
func DesignFormatFromMIME(mime string) (DesignFormat, bool) {
	for _, f := range DesignFormats() {
		if f.MIME() == mime {
			return f, true
		}
	}
	return 0, false
}
func (f DesignFormat) Extension() string {
	switch f {
	case DesignHTML:
		return ".html"
	case DesignMermaid:
		return ".mmd"
	case DesignExcalidraw:
		return ".excalidraw"
	case DesignScene3D:
		return ".json"
	}
	return ""
}
func (f DesignFormat) Title() string {
	switch f {
	case DesignHTML:
		return "AI screen.html"
	case DesignMermaid:
		return "AI diagram.mmd"
	case DesignExcalidraw:
		return "AI board.excalidraw"
	case DesignScene3D:
		return "AI scene.json"
	}
	return ""
}
func (f DesignFormat) FenceLanguage() string {
	switch f {
	case DesignHTML:
		return "html"
	case DesignMermaid:
		return "mermaid"
	default:
		return "json"
	}
}
func (f DesignFormat) AttachmentKind() string {
	if f == DesignHTML || f == DesignMermaid {
		return "mockup"
	}
	return "design"
}
func (f DesignFormat) DefaultGroup() string {
	switch f {
	case DesignHTML:
		return "Screens"
	case DesignMermaid:
		return "Diagrams"
	case DesignExcalidraw:
		return "Boards"
	case DesignScene3D:
		return "3D"
	}
	return ""
}
func ParseDesignFormat(raw string) (DesignFormat, error) {
	s := strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, strings.TrimSpace(raw))
	for _, f := range DesignFormats() {
		if f.String() == s {
			return f, nil
		}
	}
	return 0, core.Error{Kind: core.Invalid, Detail: "unknown design format " + rustdebug.Quote(s) + " (expected html | mermaid | excalidraw | scene3d)"}
}
func ParseDesignOrDefault(raw *string, fallback DesignFormat) (DesignFormat, error) {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return fallback, nil
	}
	return ParseDesignFormat(*raw)
}
func (f DesignFormat) MarshalJSON() ([]byte, error) {
	if f.String() == "" {
		return nil, fmt.Errorf("invalid DesignFormat %d", uint8(f))
	}
	return json.Marshal(f.String())
}
func (f *DesignFormat) UnmarshalJSON(raw []byte) error {
	name, e := serdejson.ParseEnum(raw, []string{"html", "mermaid", "excalidraw", "scene3d"})
	if e != nil {
		return e
	}
	for _, candidate := range DesignFormats() {
		if name == candidate.String() {
			*f = candidate
			return nil
		}
	}
	return fmt.Errorf("unreachable validated design format %q", name)
}

func designHTMLEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}
func (f DesignFormat) BaseStub(title string) string {
	switch f {
	case DesignMermaid:
		return "flowchart TD\n  A([\"Generating…\"])\n"
	case DesignHTML:
		title = designHTMLEscape(title)
		return "<!doctype html><html><head><meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width, initial-scale=1\"><title>" + title + "</title></head><body style=\"font:15px/1.5 system-ui;padding:40px;color:#334155\"><p>Generating a screen for <strong>" + title + "</strong>…</p></body></html>\n"
	case DesignExcalidraw:
		return "{\"appState\":{\"gridSize\":20,\"viewBackgroundColor\":\"#ffffff\"},\"elements\":[],\"files\":{},\"source\":\"otto\",\"type\":\"excalidraw\",\"version\":2}\n"
	case DesignScene3D:
		return designhall.EmptySceneJSON(title) + "\n"
	}
	return ""
}
