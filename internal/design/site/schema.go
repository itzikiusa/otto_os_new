package site

import (
	"encoding/json"
	"otto/internal/core"
	"otto/internal/designhall"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
)

const SiteType = "otto-site"

var SectionBlocks = []string{"nav/bar", "hero/split", "hero/centered", "hero/fullbleed", "hero/stacked", "features/grid", "features/alternating", "features/bento", "features/steps", "features/stats", "social/logos", "social/testimonials", "social/quote", "pricing/tiers", "pricing/compare", "pricing/single", "faq/accordion", "faq/grid", "cta/band", "cta/split", "cta/card", "content/text", "media/3d-embed", "media/video", "media/gallery", "footer/columns", "footer/simple"}
var ItemBlocks = []string{"item/link", "item/feature", "item/step", "item/stat", "item/logo", "item/testimonial", "item/tier", "item/faq", "item/column", "embed/3d", "embed/image"}
var Motions = []string{"none", "fade-up", "scroll-reveal", "parallax", "tilt-hover"}
var Spacings = []string{"s", "m", "l", "xl"}
var Aligns = []string{"left", "center"}
var MinHeights = []string{"auto", "80vh", "100vh"}
var Breakpoints = []string{"desktop", "tablet", "mobile"}
var Stacks = []string{"media-first", "media-last"}
var Gradients = []string{"soft", "primary", "ink", "sunset"}

func MediaSlot(block string) []string {
	switch block {
	case "hero/split", "hero/fullbleed":
		return []string{"embed/3d", "embed/image"}
	case "hero/centered", "hero/stacked":
		return []string{"embed/image", "embed/3d"}
	case "media/3d-embed":
		return []string{"embed/3d"}
	}
	return nil
}

type Props struct{ *orderedjson.Object }

func (p Props) MarshalJSON() ([]byte, error) {
	if p.Object == nil {
		return []byte(`{}`), nil
	}
	return orderedjson.Marshal(p.Object)
}
func (p *Props) UnmarshalJSON(b []byte) error {
	v, e := orderedjson.Decode(b)
	if e != nil {
		return e
	}
	o, ok := v.(*orderedjson.Object)
	if !ok {
		return core.Error{Kind: core.Invalid, Detail: "site props must be an object"}
	}
	p.Object = o
	return nil
}

type SiteDoc struct {
	Kind     string   `json:"type"`
	Version  int64    `json:"version"`
	Title    string   `json:"title"`
	Brand    *string  `json:"brand,omitempty"`
	Settings Settings `json:"settings"`
	Pages    []Page   `json:"pages"`
}
type Settings struct {
	Domain      string `json:"domain"`
	Lang        string `json:"lang"`
	Description string `json:"description"`
}
type Page struct {
	ID          string    `json:"id"`
	Title       string    `json:"title"`
	Slug        string    `json:"slug"`
	Description string    `json:"description"`
	Sections    []Section `json:"sections"`
}
type Section struct {
	ID          string     `json:"id"`
	Block       string     `json:"block"`
	Name        string     `json:"name"`
	Props       Props      `json:"props"`
	Style       Style      `json:"style"`
	Responsive  Responsive `json:"responsive"`
	Blocks      []Block    `json:"blocks"`
	DerivedFrom *string    `json:"derived_from,omitempty"`
	Hidden      bool       `json:"hidden"`
}
type Block struct {
	ID    string `json:"id"`
	Block string `json:"block"`
	Props Props  `json:"props"`
}
type Style struct {
	Background string `json:"background"`
	Spacing    string `json:"spacing"`
	Align      string `json:"align"`
	Motion     string `json:"motion"`
	MinHeight  string `json:"min_height"`
}
type Responsive struct {
	Hide        []string `json:"hide"`
	Stack       string   `json:"stack"`
	MobileAlign string   `json:"mobile_align"`
}

func (d SiteDoc) MarshalJSON() ([]byte, error) {
	type wire SiteDoc
	if d.Pages == nil {
		d.Pages = []Page{}
	}
	return json.Marshal(wire(d))
}
func (d Page) MarshalJSON() ([]byte, error) {
	type wire Page
	if d.Sections == nil {
		d.Sections = []Section{}
	}
	return json.Marshal(wire(d))
}
func (d Section) MarshalJSON() ([]byte, error) {
	type wire Section
	if d.Blocks == nil {
		d.Blocks = []Block{}
	}
	return json.Marshal(wire(d))
}
func (d Responsive) MarshalJSON() ([]byte, error) {
	type wire Responsive
	if d.Hide == nil {
		d.Hide = []string{}
	}
	return json.Marshal(wire(d))
}

type RenderedRef struct{ URI, Role string }

func (d SiteDoc) RenderedRefs() []RenderedRef {
	out := []RenderedRef{}
	seen := map[string]bool{}
	add := func(uri, role string) {
		u := trim(uri)
		if hasPrefix(u, designhall.DesignURIPrefix) && !seen[u] {
			seen[u] = true
			out = append(out, RenderedRef{u, role})
		}
	}
	for _, p := range d.Pages {
		for _, s := range p.Sections {
			if s.Hidden {
				continue
			}
			for _, k := range []string{"image", "poster"} {
				if v, ok := s.Props.Get(k); ok {
					if uri, ok := v.(string); ok {
						add(uri, "image")
					}
				}
			}
			for _, b := range s.Blocks {
				src := propText(b.Props, "src")
				if b.Block == "embed/3d" {
					add(src, "embed")
				} else if b.Block == "embed/image" {
					add(src, "image")
				}
				if v, ok := b.Props.Get("image"); ok {
					if uri, ok := v.(string); ok {
						add(uri, "image")
					}
				}
			}
		}
	}
	return out
}
func siteSchema() serdejson.Schema {
	str := func(n string) serdejson.Field { return serdejson.Field{Name: n, Kind: serdejson.String, Default: true} }
	arr := func(n string, e serdejson.Field) serdejson.Field {
		return serdejson.Field{Name: n, Kind: serdejson.Array, Element: &e, Default: true}
	}
	structure := func(n string, s serdejson.Schema) serdejson.Field {
		return serdejson.Field{Name: n, Kind: serdejson.Struct, Schema: &s, Default: true}
	}
	obj := func(n string) serdejson.Field {
		return serdejson.Field{Name: n, Kind: serdejson.Map, Element: &serdejson.Field{Kind: serdejson.Value}, Default: true}
	}
	block := serdejson.Schema{Name: "Block", Fields: []serdejson.Field{str("id"), str("block"), obj("props")}}
	style := serdejson.Schema{Name: "Style", Fields: []serdejson.Field{str("background"), str("spacing"), str("align"), str("motion"), str("min_height")}}
	responsive := serdejson.Schema{Name: "Responsive", Fields: []serdejson.Field{arr("hide", serdejson.Field{Kind: serdejson.String}), str("stack"), str("mobile_align")}}
	section := serdejson.Schema{Name: "Section", Fields: []serdejson.Field{str("id"), str("block"), str("name"), obj("props"), structure("style", style), structure("responsive", responsive), arr("blocks", serdejson.Field{Kind: serdejson.Struct, Schema: &block}), {Name: "derived_from", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "hidden", Kind: serdejson.Bool, Default: true}}}
	page := serdejson.Schema{Name: "Page", Fields: []serdejson.Field{str("id"), str("title"), str("slug"), str("description"), arr("sections", serdejson.Field{Kind: serdejson.Struct, Schema: &section})}}
	settings := serdejson.Schema{Name: "Settings", Fields: []serdejson.Field{str("domain"), str("lang"), str("description")}}
	return serdejson.Schema{Name: "SiteDoc", Fields: []serdejson.Field{str("type"), {Name: "version", Kind: serdejson.Int64, Default: true}, str("title"), {Name: "brand", Kind: serdejson.String, Nullable: true, Default: true}, structure("settings", settings), arr("pages", serdejson.Field{Kind: serdejson.Struct, Schema: &page})}}
}
func badSite(msg string) error { return core.Error{Kind: core.Invalid, Detail: msg} }
func ParseSiteDoc(bytes []byte) (SiteDoc, error) {
	v, e := orderedjson.Decode(bytes)
	if e != nil {
		return SiteDoc{}, badSite("otto-site content is not valid JSON: " + e.Error())
	}
	if e = designhall.ValidateSite(v); e != nil {
		return SiteDoc{}, e
	}
	normal, e := normalizeSiteStruct(v, siteSchema())
	if e != nil {
		return SiteDoc{}, e
	}
	b, e := orderedjson.Marshal(normal)
	if e != nil {
		return SiteDoc{}, e
	}
	var d SiteDoc
	e = json.Unmarshal(b, &d)
	return d, e
}
func normalizeSiteStruct(v any, s serdejson.Schema) (*orderedjson.Object, error) {
	fields, e := serdejson.ParseContentValue(v, s)
	if e != nil {
		return nil, badSite("otto-site document does not match the schema: " + e.Error())
	}
	out := orderedjson.New()
	for _, f := range s.Fields {
		raw, found := fields[f.Name]
		var v any
		if found {
			var e error
			v, e = orderedjson.Decode(raw)
			if e != nil {
				return nil, e
			}
		} else {
			switch f.Kind {
			case serdejson.String:
				v = ""
			case serdejson.Int64:
				v = json.Number("0")
			case serdejson.Bool:
				v = false
			case serdejson.Array:
				v = []any{}
			case serdejson.Map, serdejson.Struct:
				v = orderedjson.New()
			}
		}
		if f.Nullable && (!found || v == nil) {
			continue
		}
		n, e := normalizeSiteField(v, f)
		if e != nil {
			return nil, e
		}
		out.Set(f.Name, n)
	}
	return out, nil
}
func normalizeSiteField(v any, f serdejson.Field) (any, error) {
	switch f.Kind {
	case serdejson.Struct:
		return normalizeSiteStruct(v, *f.Schema)
	case serdejson.Array:
		a := v.([]any)
		out := make([]any, len(a))
		for i, x := range a {
			n, e := normalizeSiteField(x, *f.Element)
			if e != nil {
				return nil, e
			}
			out[i] = n
		}
		return out, nil
	}
	return v, nil
}
