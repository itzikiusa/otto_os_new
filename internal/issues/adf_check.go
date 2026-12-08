package issues

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"otto/internal/orderedjson"
)

func adfObject(v any) map[string]any {
	if o, ok := v.(*orderedjson.Object); ok {
		m := make(map[string]any, o.Len())
		o.Range(func(k string, v any) bool { m[k] = v; return true })
		return m
	}
	if d, ok := v.(ADFDocument); ok {
		return map[string]any(d)
	}
	m, _ := v.(map[string]any)
	return m
}
func adfArray(v any) []any                      { a, _ := v.([]any); return a }
func adfString(v any) string                    { s, _ := v.(string); return s }
func adfAttr(node any, key string) any          { return adfObject(adfObject(node)["attrs"])[key] }
func adfAttrString(node any, key string) string { return adfString(adfAttr(node, key)) }
func adfUint(v any) (uint64, bool) {
	switch n := v.(type) {
	case json.Number:
		u, e := strconv.ParseUint(string(n), 10, 64)
		return u, e == nil
	case int:
		if n >= 0 {
			return uint64(n), true
		}
	case uint:
		return uint64(n), true
	case uint16:
		return uint64(n), true
	case int8:
		if n >= 0 {
			return uint64(n), true
		}
	case int16:
		if n >= 0 {
			return uint64(n), true
		}
	case int32:
		if n >= 0 {
			return uint64(n), true
		}
	case uint64:
		return n, true
	case uint32:
		return uint64(n), true
	case uint8:
		return uint64(n), true
	case int64:
		if n >= 0 {
			return uint64(n), true
		}
	}
	return 0, false
}

// Typed values match the source's serde_json::Value API. Only externally
// supplied JSON needs serde deserialization rules; reserializing an emitted
// tree would incorrectly add a128-level parsing limit to an internal value.
func decodeADF(value any) (any, error) {
	var raw []byte
	switch v := value.(type) {
	case json.RawMessage:
		raw = v
	case []byte:
		raw = v
	default:
		return value, nil
	}
	return orderedjson.Decode(raw)
}

var adfInlineNames = []string{"text", "hardBreak", "mention", "emoji", "inlineCard", "date", "status"}
var adfDocBlocks = []string{"paragraph", "heading", "bulletList", "orderedList", "taskList", "codeBlock", "blockquote", "panel", "rule", "table"}
var adfListItemNames = []string{"paragraph", "bulletList", "orderedList", "codeBlock"}
var adfQuoteNames = []string{"paragraph", "bulletList", "orderedList", "codeBlock"}
var adfPanelNames = []string{"paragraph", "heading", "bulletList", "orderedList"}
var adfCellNames = []string{"paragraph", "heading", "bulletList", "orderedList", "codeBlock", "blockquote", "panel", "rule"}

func ValidateADF(raw any) error {
	v, e := decodeADF(raw)
	if e != nil {
		return e
	}
	doc := adfObject(v)
	if adfString(doc["type"]) != "doc" {
		return fmt.Errorf(`root: type must be "doc"`)
	}
	if n, ok := adfUint(doc["version"]); !ok || n != 1 {
		return fmt.Errorf("root: version must be 1")
	}
	content, ok := doc["content"].([]any)
	if !ok {
		return fmt.Errorf("root: content must be an array")
	}
	return adfChildren(content, "content", adfDocBlocks, "doc", false)
}
func adfChildren(nodes []any, path string, allowed []string, parent string, allowMarks bool) error {
	for n, node := range nodes {
		p := fmt.Sprintf("%s[%d]", path, n)
		ty := adfString(adfObject(node)["type"])
		if !containsString(allowed, ty) {
			return fmt.Errorf("%s: a %s cannot contain \"%s\"", p, parent, ty)
		}
		if e := checkADFNode(node, ty, p, allowMarks); e != nil {
			return e
		}
	}
	return nil
}
func adfContent(node any, p string, minChildren int) ([]any, error) {
	value, exists := adfObject(node)["content"]
	c := []any{}
	if exists {
		var ok bool
		c, ok = value.([]any)
		if !ok {
			return nil, fmt.Errorf("%s: content must be an array", p)
		}
	}
	if len(c) < minChildren {
		return nil, fmt.Errorf("%s: needs at least %d child node(s)", p, minChildren)
	}
	return c, nil
}
func checkADFNode(value any, ty, p string, allowMarks bool) error {
	node := adfObject(value)
	if _, exists := node["marks"]; ty != "text" && exists {
		return fmt.Errorf("%s: only text nodes carry marks", p)
	}
	cp := p + ".content"
	child := func(min int, allowed []string, marks bool) error {
		c, e := adfContent(node, p, min)
		if e != nil {
			return e
		}
		return adfChildren(c, cp, allowed, ty, marks)
	}
	switch ty {
	case "text":
		if adfString(node["text"]) == "" {
			return fmt.Errorf("%s: empty text node", p)
		}
		if marks, exists := node["marks"]; exists {
			if !allowMarks {
				return fmt.Errorf("%s: marks are not allowed here", p)
			}
			return checkADFMarks(marks, p)
		}
	case "hardBreak", "rule":
		c, e := adfContent(node, p, 0)
		if e != nil {
			return e
		}
		if len(c) > 0 {
			return fmt.Errorf("%s: %s has no content", p, ty)
		}
	case "mention", "emoji", "inlineCard", "date", "status":
	case "paragraph":
		return child(0, adfInlineNames, true)
	case "heading":
		level, _ := adfUint(adfAttr(node, "level"))
		if level < 1 || level > 6 {
			return fmt.Errorf("%s: heading level must be 1-6", p)
		}
		return child(0, adfInlineNames, true)
	case "bulletList", "orderedList":
		if order, exists := adfObject(node["attrs"])["order"]; exists {
			if _, ok := adfUint(order); !ok {
				return fmt.Errorf("%s: order must be a non-negative integer", p)
			}
		}
		return child(1, []string{"listItem"}, false)
	case "listItem":
		c, e := adfContent(node, p, 1)
		if e != nil {
			return e
		}
		first := adfString(adfObject(c[0])["type"])
		if first != "paragraph" && first != "codeBlock" {
			return fmt.Errorf("%s[0]: a listItem must open with a paragraph or codeBlock", cp)
		}
		return adfChildren(c, cp, adfListItemNames, ty, false)
	case "taskList":
		if adfAttrString(node, "localId") == "" {
			return fmt.Errorf("%s: taskList needs attrs.localId", p)
		}
		c, e := adfContent(node, p, 1)
		if e != nil {
			return e
		}
		if adfString(adfObject(c[0])["type"]) != "taskItem" {
			return fmt.Errorf("%s[0]: a taskList must open with a taskItem", cp)
		}
		return adfChildren(c, cp, []string{"taskItem", "taskList"}, ty, false)
	case "taskItem":
		if adfAttrString(node, "localId") == "" {
			return fmt.Errorf("%s: taskItem needs attrs.localId", p)
		}
		state := adfAttrString(node, "state")
		if state != "TODO" && state != "DONE" {
			return fmt.Errorf("%s: taskItem state must be TODO or DONE", p)
		}
		return child(0, adfInlineNames, true)
	case "codeBlock":
		if language, exists := adfObject(node["attrs"])["language"]; exists {
			if _, ok := language.(string); !ok {
				return fmt.Errorf("%s: codeBlock language must be a string", p)
			}
		}
		return child(0, []string{"text"}, false)
	case "blockquote":
		return child(1, adfQuoteNames, false)
	case "panel":
		kind := adfAttrString(node, "panelType")
		if !containsString([]string{"info", "note", "warning", "success", "error"}, kind) {
			return fmt.Errorf("%s: unknown panelType \"%s\"", p, kind)
		}
		return child(1, adfPanelNames, false)
	case "table":
		rows, e := adfContent(node, p, 1)
		if e != nil {
			return e
		}
		if e = adfChildren(rows, cp, []string{"tableRow"}, ty, false); e != nil {
			return e
		}
		w0 := len(adfArray(adfObject(rows[0])["content"]))
		for n, r := range rows {
			width := len(adfArray(adfObject(r)["content"]))
			if width != w0 {
				return fmt.Errorf("%s[%d]: row has %d cells, the header row has %d", cp, n, width, w0)
			}
		}
	case "tableRow":
		return child(1, []string{"tableHeader", "tableCell"}, false)
	case "tableHeader", "tableCell":
		return child(1, adfCellNames, false)
	default:
		return fmt.Errorf("%s: unknown node type \"%s\"", p, ty)
	}
	return nil
}
func checkADFMarks(value any, p string) error {
	marks, ok := value.([]any)
	if !ok {
		return fmt.Errorf("%s: marks must be an array", p)
	}
	seen := []string{}
	for _, mark := range marks {
		ty := adfString(adfObject(mark)["type"])
		if !containsString([]string{"strong", "em", "strike", "code", "link", "underline"}, ty) {
			return fmt.Errorf("%s: unknown mark \"%s\"", p, ty)
		}
		if containsString(seen, ty) {
			return fmt.Errorf("%s: duplicate %s mark", p, ty)
		}
		if ty == "link" && adfAttrString(mark, "href") == "" {
			return fmt.Errorf("%s: link mark needs attrs.href", p)
		}
		seen = append(seen, ty)
	}
	if containsString(seen, "code") {
		for _, ty := range seen {
			if ty != "code" && ty != "link" {
				return fmt.Errorf("%s: the code mark combines only with link", p)
			}
		}
	}
	return nil
}
func ADFOutline(raw any) []string {
	v, e := decodeADF(raw)
	if e != nil {
		return []string{}
	}
	out := []string{}
	for _, n := range adfArray(adfObject(v)["content"]) {
		adfNodeOutline(n, &out)
	}
	return out
}
func adfNodeOutline(node any, out *[]string) {
	object := adfObject(node)
	ty := adfString(object["type"])
	kids := adfArray(object["content"])
	entry := ""
	switch ty {
	case "text", "hardBreak", "mention", "emoji", "inlineCard", "date", "status":
		return
	case "heading":
		level, _ := json.Marshal(adfAttr(node, "level"))
		entry = "heading:" + string(level)
	case "bulletList", "orderedList", "taskList":
		entry = fmt.Sprintf("%s[%d]", ty, len(kids))
	case "codeBlock":
		entry = "codeBlock:" + adfAttrString(node, "language")
	case "panel":
		entry = "panel:" + adfAttrString(node, "panelType")
	case "taskItem":
		entry = "taskItem:" + adfAttrString(node, "state")
	case "table":
		cells := []any{}
		if len(kids) > 0 {
			cells = adfArray(adfObject(kids[0])["content"])
		}
		header := len(cells) > 0
		for _, c := range cells {
			header = header && adfString(adfObject(c)["type"]) == "tableHeader"
		}
		suffix := ""
		if header {
			suffix = ",header"
		}
		entry = fmt.Sprintf("table[%dx%d%s]", len(kids), len(cells), suffix)
	default:
		entry = ty
	}
	*out = append(*out, entry)
	for _, k := range kids {
		adfNodeOutline(k, out)
	}
}
func ADFPlainText(raw any) string {
	v, e := decodeADF(raw)
	if e != nil {
		return ""
	}
	var out strings.Builder
	adfCollectText(v, &out)
	return strings.Join(strings.Fields(out.String()), " ")
}
func adfCollectText(node any, out *strings.Builder) {
	object := adfObject(node)
	if text, ok := object["text"].(string); ok {
		out.WriteString(text)
	}
	if adfString(object["type"]) == "hardBreak" {
		out.WriteByte(' ')
	}
	if kids, ok := object["content"].([]any); ok {
		for _, k := range kids {
			adfCollectText(k, out)
		}
		out.WriteByte(' ')
	}
}
