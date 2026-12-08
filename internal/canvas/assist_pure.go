package canvas

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"otto/internal/agentrun"
	"otto/internal/orderedjson"
	"otto/internal/textutil"
	"strings"
)

//go:embed prompts/mermaid.txt
var mermaidPrompt string

//go:embed prompts/excalidraw.txt
var excalidrawPrompt string

//go:embed prompts/d2.txt
var d2Prompt string

func canvasValue(v any, key string) any {
	switch o := v.(type) {
	case *orderedjson.Object:
		x, _ := o.Get(key)
		return x
	case map[string]any:
		return o[key]
	default:
		return nil
	}
}
func docFormat(doc any) string {
	if f, ok := canvasValue(doc, "format").(string); ok && (f == "mermaid" || f == "excalidraw" || f == "d2") {
		return f
	}
	return "mermaid"
}
func currentSource(doc any, format string) string {
	if s, ok := canvasValue(doc, "source").(string); ok && strings.TrimSpace(s) != "" {
		return s
	}
	return baseSource(format)
}
func baseSource(format string) string {
	switch format {
	case "excalidraw":
		return "{\n  \"type\": \"excalidraw\",\n  \"version\": 2,\n  \"source\": \"otto\",\n  \"elements\": []\n}\n"
	case "d2":
		return "direction: right\n"
	default:
		return "flowchart TD\n"
	}
}
func fileName(format string) string {
	switch format {
	case "excalidraw":
		return "canvas.json"
	case "d2":
		return "canvas.d2"
	default:
		return "canvas.mermaid"
	}
}
func buildDoc(base any, format, source string) *orderedjson.Object {
	var doc *orderedjson.Object
	if o, ok := base.(*orderedjson.Object); ok {
		doc = orderedjson.Clone(o).(*orderedjson.Object)
	} else if m, ok := base.(map[string]any); ok {
		// Caller-supplied maps have no insertion order. Production documents enter
		// through orderedjson.Decode; this conversion retains values for Go callers.
		raw, _ := orderedjson.Marshal(m)
		v, _ := orderedjson.Decode(raw)
		doc, _ = v.(*orderedjson.Object)
	}
	if doc == nil {
		doc = orderedjson.New()
	}
	if _, ok := doc.Get("type"); !ok {
		doc.Set("type", "otto-canvas")
	}
	if _, ok := doc.Get("version"); !ok {
		doc.Set("version", json.Number("1"))
	}
	doc.Set("format", format)
	doc.Set("source", source)
	return doc
}
func inlineSource(current string) string {
	if len(current) <= 12000 {
		return current
	}
	return fmt.Sprintf("(large — %d bytes; READ the file before editing it)", len(current))
}
func buildAssistPrompt(userPrompt, format, file, current string) string {
	template := mermaidPrompt
	switch format {
	case "excalidraw":
		template = excalidrawPrompt
	case "d2":
		template = d2Prompt
	}
	return strings.NewReplacer("{file}", file, "{shown}", inlineSource(current), "{user_prompt}", userPrompt, "{{", "{", "}}", "}").Replace(template)
}
func newAssistResult() AssistResult { return AssistResult{Nodes: []any{}, Edges: []any{}} }
func resultFor(format, source, note string) AssistResult {
	r := newAssistResult()
	r.Format = format
	r.Note = note
	switch format {
	case "excalidraw":
		if value, err := orderedjson.Decode([]byte(source)); err == nil {
			if raw, err := orderedjson.Marshal(value); err == nil {
				message := json.RawMessage(raw)
				r.Excalidraw = &message
			}
		}
	case "d2":
		r.D2 = &source
	default:
		r.Mermaid = &source
	}
	return r
}
func proseBeforeFence(raw string) string {
	cut := strings.Index(raw, "```")
	if cut < 0 {
		cut = len(raw)
	}
	prose := strings.TrimSpace(raw[:cut])
	if prose == "" {
		return "Updated the canvas."
	}
	return prose
}
func parseAssist(raw string) AssistResult {
	r := newAssistResult()
	if src, ok := agentrun.ExtractFenced(raw, "d2"); ok {
		r.D2 = &src
		r.Note = proseBeforeFence(raw)
		return r
	}
	if src, ok := agentrun.ExtractFenced(raw, "mermaid"); ok {
		r.Mermaid = &src
		r.Note = proseBeforeFence(raw)
		return r
	}
	var diagram any
	_, ok := textutil.ExtractJSONRawWhere(raw, func(span string) bool {
		v, err := orderedjson.Decode([]byte(span))
		if err != nil {
			return false
		}
		elements, _ := canvasValue(v, "elements").([]any)
		nodes, _ := canvasValue(v, "nodes").([]any)
		if len(elements) == 0 && len(nodes) == 0 {
			return false
		}
		diagram = v
		return true
	})
	if ok {
		if elements, _ := canvasValue(diagram, "elements").([]any); len(elements) > 0 {
			if encoded, err := orderedjson.Marshal(diagram); err == nil {
				message := json.RawMessage(encoded)
				r.Excalidraw = &message
				r.Note = proseBeforeFence(raw)
				return r
			}
		}
		if nodes, _ := canvasValue(diagram, "nodes").([]any); len(nodes) > 0 {
			r.Nodes = nodes
			if edges, ok := canvasValue(diagram, "edges").([]any); ok {
				r.Edges = edges
			}
			r.Note = proseBeforeFence(raw)
			return r
		}
	}
	r.Note = strings.TrimSpace(raw)
	return r
}
