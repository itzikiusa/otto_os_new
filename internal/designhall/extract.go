package designhall

import (
	"otto/internal/orderedjson"
	"reflect"
	"strings"
	"unicode"
	"unicode/utf8"
)

const MaxExtractText = 64 * 1024
const MaxExtractRefs = 500

type RefTarget struct {
	URI       *DesignURI
	LegacyID  *string
	Malformed *string
}
type RawRef struct {
	Target  RefTarget
	Rel     string
	SrcNode *string
}
type Extraction struct {
	Refs []RawRef
	Text string
}

func (e *Extraction) pushRef(r RawRef) {
	if len(e.Refs) >= MaxExtractRefs {
		return
	}
	for _, old := range e.Refs {
		if reflect.DeepEqual(old, r) {
			return
		}
	}
	e.Refs = append(e.Refs, r)
}
func (e *Extraction) pushText(s string) {
	s = strings.TrimSpace(s)
	if s == "" || len(e.Text) >= MaxExtractText {
		return
	}
	if e.Text != "" {
		e.Text += " "
	}
	room := MaxExtractText - len(e.Text)
	if len(s) > room {
		s = s[:utf8Cut(s, room)]
	}
	e.Text += s
}
func utf8Cut(s string, n int) int {
	for n > 0 && n < len(s) && !utf8.RuneStart(s[n]) {
		n--
	}
	return n
}
func (e *Extraction) scan(text, rel string, node *string) {
	for _, h := range ScanDesignURIs(text) {
		target := RefTarget{URI: h.URI}
		if h.URI == nil {
			raw := h.Malformed
			target.Malformed = &raw
		}
		e.pushRef(RawRef{Target: target, Rel: rel, SrcNode: node})
	}
}
func obj(v any) *orderedjson.Object { o, _ := v.(*orderedjson.Object); return o }
func get(v any, k string) any {
	o := obj(v)
	if o == nil {
		return nil
	}
	x, _ := o.Get(k)
	return x
}
func textValue(v any) string { s, _ := v.(string); return s }
func stringPtr(v any) *string {
	s, ok := v.(string)
	if !ok {
		return nil
	}
	return &s
}
func Extract(format string, b []byte) Extraction {
	e := Extraction{Refs: []RawRef{}}
	if !utf8.Valid(b) {
		return e
	}
	text := string(b)
	switch format {
	case "html", "svg":
		e.extractHTML(text)
	case "mermaid", "d2":
		e.extractDiagram(text)
	case "png", "jpeg", "gif", "webp", "pdf", "glb":
	case "otto-brand":
		e.extractBrand(text)
	default:
		v, err := orderedjson.Decode(b)
		if err != nil {
			e.scan(text, "references", nil)
			return e
		}
		e.walkJSON(format, v, "", nil, 0)
		if format == "otto-canvas" {
			inner := textValue(get(v, "format"))
			if inner == "" {
				inner = "mermaid"
			}
			if source, ok := get(v, "source").(string); ok {
				in := Extraction{}
				if inner == "excalidraw" {
					if iv, err := orderedjson.Decode([]byte(source)); err == nil {
						in.walkJSON("excalidraw", iv, "", nil, 0)
					}
				} else {
					in.extractDiagram(source)
				}
				for _, r := range in.Refs {
					e.pushRef(r)
				}
				e.pushText(in.Text)
			}
		}
	}
	return e
}
func whiteboard(format string) bool {
	return format == "mermaid" || format == "d2" || format == "excalidraw" || format == "otto-canvas"
}
func RelationForKey(format, key string) string {
	switch key {
	case "src", "embed", "model", "media", "poster":
		return "embeds"
	case "component", "component_ref", "instance_of":
		return "uses_component"
	case "brand", "brand_kit", "tokens", "theme":
		return "uses_tokens"
	case "derived_from", "fork_of":
		return "derived_from"
	case "variant_of":
		return "variant_of"
	case "resized_from":
		return "resized_from"
	}
	if whiteboard(format) {
		return "describes"
	}
	return "references"
}
func inStrings(s string, a []string) bool {
	for _, x := range a {
		if x == s {
			return true
		}
	}
	return false
}

var extractTextKeys = []string{"text", "originalText", "title", "label", "name", "heading", "subheading", "headline", "copy", "body", "caption", "alt", "description", "notes", "content", "cta"}
var siteTextKeys = []string{"title", "name", "description", "eyebrow", "headline", "subhead", "heading", "subheading", "body", "trust", "label", "quote", "role", "question", "answer", "blurb", "features", "price", "value", "caption", "alt", "tagline", "legal", "logo", "note", "badge", "primary_label", "secondary_label", "cta_label", "button_label"}

func (e *Extraction) walkJSON(format string, v any, key string, node *string, depth int) {
	if depth > 64 {
		return
	}
	switch x := v.(type) {
	case *orderedjson.Object:
		if own := stringPtr(get(x, "id")); own != nil {
			node = own
		}
		if format == "scene3d" && textValue(get(x, "type")) == "gltf" {
			if aid := stringPtr(get(x, "attachment_id")); aid != nil {
				e.pushRef(RawRef{Target: RefTarget{LegacyID: aid}, Rel: "embeds", SrcNode: node})
			}
		}
		x.Range(func(k string, child any) bool {
			if format == "otto-canvas" && depth == 0 && k == "source" {
				return true
			}
			if format == "otto-brand" && obj(child) != nil && k != "meta" {
				e.pushText(k)
			}
			e.walkJSON(format, child, k, node, depth+1)
			return true
		})
	case []any:
		for _, child := range x {
			e.walkJSON(format, child, key, node, depth+1)
		}
	case string:
		if strings.Contains(x, DesignURIPrefix) {
			rel := RelationForKey(format, key)
			if format == "otto-site" && key == "image" {
				rel = "embeds"
			}
			e.scan(x, rel, node)
		} else if format == "scene3d" && strings.HasPrefix(x, "token:") {
			e.pushText(x[len("token:"):])
		} else {
			keys := extractTextKeys
			if format == "otto-site" {
				keys = siteTextKeys
			}
			if inStrings(key, keys) {
				e.pushText(x)
			}
		}
	}
}
func (e *Extraction) extractBrand(text string) {
	v, err := orderedjson.Decode([]byte(text))
	if err != nil {
		e.scan(text, "references", nil)
		return
	}
	root := obj(v)
	if root == nil {
		return
	}
	if n := stringPtr(get(root, "name")); n != nil {
		e.pushText(*n)
	}
	for _, g := range []string{"color", "font", "type", "radius", "space"} {
		if group := obj(get(root, g)); group != nil {
			group.Range(func(name string, tok any) bool {
				if strings.HasPrefix(name, "$") {
					return true
				}
				e.pushText(name)
				e.pushText(g + "." + name)
				if d := stringPtr(get(tok, "$description")); d != nil {
					e.pushText(*d)
				}
				if g == "font" {
					if s := stringPtr(get(tok, "$value")); s != nil {
						e.pushText(*s)
					}
				}
				return true
			})
		}
	}
	if logos, ok := get(root, "logos").([]any); ok {
		for _, l := range logos {
			if obj(l) == nil {
				continue
			}
			if n := stringPtr(get(l, "name")); n != nil {
				e.pushText(*n)
			}
			kind := textValue(get(l, "kind"))
			if _, ok := get(l, "kind").(string); !ok {
				kind = "full"
			}
			if a := stringPtr(get(l, "asset")); a != nil && strings.Contains(*a, DesignURIPrefix) {
				node := "logos." + kind
				e.scan(*a, "embeds", &node)
			}
		}
	}
	for _, g := range []string{"voice", "imagery"} {
		if o := obj(get(root, g)); o != nil {
			if s := stringPtr(get(o, "summary")); s != nil {
				e.pushText(*s)
			}
			for _, k := range []string{"do", "dont"} {
				if items, ok := get(o, k).([]any); ok {
					for _, x := range items {
						if s, ok := x.(string); ok {
							e.pushText(s)
						}
					}
				}
			}
		}
	}
	root.Range(func(k string, v any) bool {
		if k != "logos" {
			e.brandWalk(v, k, 0)
		}
		return true
	})
}
func (e *Extraction) brandWalk(v any, key string, depth int) {
	if depth > 32 {
		return
	}
	switch x := v.(type) {
	case *orderedjson.Object:
		x.Range(func(k string, c any) bool { e.brandWalk(c, k, depth+1); return true })
	case []any:
		for _, c := range x {
			e.brandWalk(c, key, depth+1)
		}
	case string:
		if strings.Contains(x, DesignURIPrefix) {
			e.scan(x, RelationForKey("otto-brand", key), nil)
		}
	}
}
func asciiLower(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + 32
		}
		return r
	}, s)
}
func attrNameBefore(before string) *string {
	t := strings.TrimSpace(strings.TrimRight(before, "\"'"))
	if !strings.HasSuffix(t, "=") {
		return nil
	}
	t = strings.TrimSpace(t[:len(t)-1])
	i := len(t)
	for i > 0 && (uriAlnum(t[i-1]) || t[i-1] == '-' || t[i-1] == ':') {
		i--
	}
	if i == len(t) {
		return nil
	}
	s := asciiLower(t[i:])
	return &s
}
func nameBefore(s string, i int) bool {
	if i == 0 {
		return false
	}
	b := s[i-1]
	return uriAlnum(b) || b == '-'
}
func enclosingTagID(before string) *string {
	at := strings.LastIndexByte(before, '<')
	if at < 0 {
		return nil
	}
	tag := before[at:]
	if strings.Contains(tag, ">") {
		return nil
	}
	for _, q := range []string{"id=\"", "id='"} {
		i := strings.Index(tag, q)
		if i < 0 {
			continue
		}
		rest := tag[i+len(q):]
		end := strings.IndexAny(rest, "\"'")
		if end < 0 {
			return nil
		}
		if end > 0 && !nameBefore(tag, i) {
			s := rest[:end]
			return &s
		}
	}
	return nil
}
func (e *Extraction) extractHTML(text string) {
	for _, h := range ScanDesignURIs(text) {
		before := text[:h.Offset]
		rel := "references"
		if a := attrNameBefore(before); a != nil && inStrings(*a, []string{"src", "data", "poster", "data-src", "href:embed"}) {
			rel = "embeds"
		}
		target := RefTarget{URI: h.URI}
		if h.URI == nil {
			raw := h.Malformed
			target.Malformed = &raw
		}
		e.pushRef(RawRef{Target: target, Rel: rel, SrcNode: enclosingTagID(before)})
	}
	e.pushText(VisibleText(text))
}
func VisibleText(html string) string {
	lower := asciiLower(html)
	var out strings.Builder
	i := 0
	for i < len(html) && out.Len() < MaxExtractText {
		if html[i] == '<' {
			from := i
			for _, tag := range []string{"script", "style"} {
				if strings.HasPrefix(lower[i+1:], tag) {
					if at := strings.Index(lower[i:], "</"+tag); at >= 0 {
						from = i + at
						break
					}
				}
			}
			end := strings.IndexByte(lower[from:], '>')
			if end < 0 {
				break
			}
			i = from + end + 1
			out.WriteByte(' ')
			continue
		}
		next := strings.IndexByte(html[i:], '<')
		if next < 0 {
			next = len(html) - i
		}
		out.WriteString(html[i : i+next])
		i += next
	}
	s := out.String()
	for _, pair := range [][2]string{{"&nbsp;", " "}, {"&lt;", "<"}, {"&gt;", ">"}, {"&quot;", "\""}, {"&#39;", "'"}, {"&amp;", "&"}} {
		s = strings.ReplaceAll(s, pair[0], pair[1])
	}
	return strings.Join(strings.Fields(s), " ")
}

// Rust str::lines splits LF and CRLF but retains a final bare CR.
func rustLines(s string) []string {
	if s == "" {
		return nil
	}
	out := strings.Split(s, "\n")
	if out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	for i := range out {
		if i < len(out)-1 || strings.HasSuffix(s, "\n") {
			out[i] = strings.TrimSuffix(out[i], "\r")
		}
	}
	return out
}
func diagramNode(line string) *string {
	t := strings.TrimSpace(line)
	if strings.HasPrefix(t, "click ") {
		rest := strings.TrimLeftFunc(t[len("click "):], unicode.IsSpace)
		id := strings.FieldsFunc(rest, unicode.IsSpace)
		if len(id) > 0 {
			return &id[0]
		}
		return nil
	}
	if at := strings.Index(t, ".link"); at >= 0 {
		id := strings.TrimSpace(t[:at])
		if id != "" && strings.IndexFunc(id, unicode.IsSpace) < 0 {
			return &id
		}
	}
	return nil
}
func (e *Extraction) extractDiagram(text string) {
	for _, line := range rustLines(text) {
		if strings.Contains(line, DesignURIPrefix) {
			e.scan(line, "describes", diagramNode(line))
		}
	}
	e.pushText(text)
}
func NodeIDs(format string, b []byte) map[string]bool {
	if !utf8.Valid(b) {
		return nil
	}
	text := string(b)
	switch format {
	case "mermaid", "d2", "png", "jpeg", "gif", "webp", "pdf", "glb":
		return nil
	case "html", "svg":
		ids := map[string]bool{}
		from := 0
		for len(ids) < 20000 {
			at := strings.Index(text[from:], "id=")
			if at < 0 {
				break
			}
			at += from
			from = at + 3
			if nameBefore(text, at) {
				continue
			}
			rest := text[from:]
			if len(rest) == 0 || (rest[0] != '"' && rest[0] != '\'') {
				continue
			}
			if end := strings.IndexByte(rest[1:], rest[0]); end >= 0 {
				ids[rest[1:1+end]] = true
			}
		}
		return ids
	default:
		v, err := orderedjson.Decode(b)
		if err != nil {
			return nil
		}
		ids := map[string]bool{}
		collectIDs(v, 0, ids)
		if format == "scene3d" {
			for _, pair := range [][2]string{{"cameras", "view:"}, {"states", "state:"}} {
				if items, ok := get(v, pair[0]).([]any); ok {
					for _, x := range items {
						if id := stringPtr(get(x, "id")); id != nil {
							ids[pair[1]+*id] = true
						}
					}
				}
			}
		}
		return ids
	}
}
func collectIDs(v any, depth int, ids map[string]bool) {
	if depth > 64 || len(ids) >= 20000 {
		return
	}
	switch x := v.(type) {
	case *orderedjson.Object:
		if id := stringPtr(get(x, "id")); id != nil {
			ids[*id] = true
		}
		x.Range(func(_ string, c any) bool { collectIDs(c, depth+1, ids); return true })
	case []any:
		for _, c := range x {
			collectIDs(c, depth+1, ids)
		}
	}
}
