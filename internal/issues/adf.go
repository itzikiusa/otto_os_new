package issues

import (
	"fmt"
	"strings"
	"unicode"
)

// TextToADF is the source's plain-text/bullet converter, distinct from the
// richer MarkdownToADF emitter. Existing callers depend on both behaviors.
func TextToADF(text string) ADFDocument {
	content := []any{}
	for _, chunk := range strings.Split(text, "\n\n") {
		chunk = strings.TrimSpace(chunk)
		if chunk == "" {
			continue
		}
		lines := strings.Split(chunk, "\n")
		for i := 0; i < len(lines); {
			line := strings.TrimSpace(lines[i])
			if strings.HasPrefix(line, "- ") {
				items := []any{}
				for i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i]), "- ") {
					bullet := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(lines[i]), "- "))
					items = append(items, adfNode{"type": "listItem", "content": []any{adfNode{"type": "paragraph", "content": []any{adfNode{"type": "text", "text": bullet}}}}})
					i++
				}
				content = append(content, adfNode{"type": "bulletList", "content": items})
			} else {
				para := []any{}
				for i < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[i]), "- ") {
					text := strings.TrimSpace(lines[i])
					if text != "" {
						if len(para) > 0 {
							para = append(para, adfNode{"type": "hardBreak"})
						}
						para = append(para, adfNode{"type": "text", "text": text})
					}
					i++
				}
				if len(para) > 0 {
					content = append(content, adfNode{"type": "paragraph", "content": para})
				}
			}
		}
	}
	return ADFDocument{"type": "doc", "version": 1, "content": content}
}
func ADFLossyNodes(doc any) []string {
	v, e := decodeADF(doc)
	if e != nil {
		return []string{}
	}
	out := []string{}
	var walk func(any)
	walk = func(node any) {
		object := adfObject(node)
		ty := adfString(object["type"])
		if containsString([]string{"media", "mediaSingle", "mediaGroup", "mediaInline", "mention", "inlineCard", "blockCard", "embedCard", "status", "date", "emoji", "extension", "bodiedExtension", "inlineExtension"}, ty) && !containsString(out, ty) {
			out = append(out, ty)
		}
		for _, child := range adfArray(object["content"]) {
			walk(child)
		}
	}
	walk(v)
	return out
}
func ADFToMarkdown(doc any) string {
	v, e := decodeADF(doc)
	if e != nil {
		return ""
	}
	var out strings.Builder
	renderADFNode(v, &out)
	return strings.TrimRightFunc(out.String(), unicode.IsSpace)
}
func renderADFNode(node any, out *strings.Builder) {
	object := adfObject(node)
	kind := adfString(object["type"])
	kids := adfArray(object["content"])
	renderKids := func() {
		for _, child := range kids {
			renderADFNode(child, out)
		}
	}
	switch kind {
	case "doc":
		renderKids()
	case "paragraph":
		renderKids()
		out.WriteString("\n\n")
	case "heading":
		level, ok := adfUint(adfAttr(node, "level"))
		if !ok {
			level = 1
		}
		out.WriteString(strings.Repeat("#", int(min(level, 6))))
		out.WriteByte(' ')
		renderKids()
		out.WriteString("\n\n")
	case "text":
		result := adfString(object["text"])
		link := ""
		hasLink := false
		for _, mark := range adfArray(object["marks"]) {
			switch adfString(adfObject(mark)["type"]) {
			case "strong":
				result = "**" + result + "**"
			case "em":
				result = "_" + result + "_"
			case "code":
				result = "`" + result + "`"
			case "link":
				link = adfAttrString(mark, "href")
				hasLink = true
			}
		}
		if hasLink {
			result = "[" + result + "](" + link + ")"
		}
		out.WriteString(result)
	case "hardBreak":
		out.WriteByte('\n')
	case "bulletList":
		renderKids()
		out.WriteByte('\n')
	case "orderedList":
		for index, child := range kids {
			fmt.Fprintf(out, "%d. ", index+1)
			for _, grandchild := range adfArray(adfObject(child)["content"]) {
				renderADFListItemChild(grandchild, out)
			}
			out.WriteByte('\n')
		}
		out.WriteByte('\n')
	case "listItem":
		out.WriteString("- ")
		for _, child := range kids {
			renderADFListItemChild(child, out)
		}
		out.WriteByte('\n')
	case "codeBlock":
		out.WriteString("```" + adfAttrString(node, "language") + "\n")
		for _, child := range kids {
			out.WriteString(adfString(adfObject(child)["text"]))
		}
		out.WriteString("\n```\n\n")
	default:
		renderKids()
	}
}
func renderADFListItemChild(node any, out *strings.Builder) {
	object := adfObject(node)
	if adfString(object["type"]) == "paragraph" {
		for _, child := range adfArray(object["content"]) {
			renderADFNode(child, out)
		}
	} else {
		renderADFNode(node, out)
	}
}
