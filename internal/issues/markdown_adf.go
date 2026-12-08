package issues

import (
	"fmt"
	"strings"
)

type ADFDocument map[string]any
type adfNode = map[string]any

func adfMarkJSON(m mdMark) adfNode {
	switch m.kind {
	case mdStrong:
		return adfNode{"type": "strong"}
	case mdEm:
		return adfNode{"type": "em"}
	case mdStrike:
		return adfNode{"type": "strike"}
	case mdCode:
		return adfNode{"type": "code"}
	default:
		return adfNode{"type": "link", "attrs": adfNode{"href": m.href}}
	}
}
func adfInlineNodes(spans []mdInline, extra []mdMark) []any {
	merged := []mdInline{}
	for _, s := range spans {
		if !s.br && len(extra) > 0 && !mdHasMark(s.marks, mdCode) {
			s.marks = withMDMarks(s.marks, extra)
		}
		if len(merged) > 0 && !merged[len(merged)-1].br && !s.br && equalMDMarks(merged[len(merged)-1].marks, s.marks) {
			merged[len(merged)-1].text += s.text
		} else if s.br || s.text != "" {
			merged = append(merged, s)
		}
	}
	out := []any{}
	for _, s := range merged {
		if s.br {
			out = append(out, adfNode{"type": "hardBreak"})
			continue
		}
		n := adfNode{"type": "text", "text": s.text}
		if len(s.marks) > 0 {
			marks := []any{}
			for _, m := range s.marks {
				marks = append(marks, adfMarkJSON(m))
			}
			n["marks"] = marks
		}
		out = append(out, n)
	}
	return out
}
func adfParagraph(nodes []any) adfNode {
	p := adfNode{"type": "paragraph"}
	if len(nodes) > 0 {
		p["content"] = nodes
	}
	return p
}

type adfCtx int

const (
	adfDoc adfCtx = iota
	adfListItem
	adfQuote
	adfPanel
)

type adfEmit struct{ ids int }

func (e *adfEmit) id(kind string) string { e.ids++; return fmt.Sprintf("otto-%s-%d", kind, e.ids) }
func (e *adfEmit) blocks(blocks []mdBlock, ctx adfCtx, out *[]any) {
	for _, b := range blocks {
		e.block(b, ctx, out)
	}
}
func (e *adfEmit) block(b mdBlock, ctx adfCtx, out *[]any) {
	switch b.kind {
	case "heading":
		if ctx == adfDoc || ctx == adfPanel {
			nodes := adfInlineNodes(mdInlines(b.text), nil)
			h := adfNode{"type": "heading", "attrs": adfNode{"level": b.level}}
			if len(nodes) > 0 {
				h["content"] = nodes
			}
			*out = append(*out, h)
		} else {
			*out = append(*out, adfParagraph(adfInlineNodes(mdInlines(b.text), []mdMark{{kind: mdStrong}})))
		}
	case "para":
		nodes := adfInlineNodes(mdParaSpans(b.lines), nil)
		if len(nodes) > 0 {
			*out = append(*out, adfParagraph(nodes))
		}
	case "code":
		if ctx == adfPanel {
			spans := []mdInline{}
			for n, l := range strings.Split(b.text, "\n") {
				if n > 0 {
					spans = append(spans, mdInline{br: true})
				}
				spans = append(spans, mdInline{text: l, marks: []mdMark{{kind: mdCode}}})
			}
			*out = append(*out, adfParagraph(adfInlineNodes(spans, nil)))
			return
		}
		node := adfNode{"type": "codeBlock"}
		if b.lang != "" {
			node["attrs"] = adfNode{"language": b.lang}
		}
		if b.text != "" {
			node["content"] = []any{adfNode{"type": "text", "text": b.text}}
		}
		*out = append(*out, node)
	case "rule":
		if ctx == adfDoc {
			*out = append(*out, adfNode{"type": "rule"})
		}
	case "quote":
		if ctx == adfDoc {
			inner := []any{}
			e.blocks(b.children, adfQuote, &inner)
			if len(inner) > 0 {
				*out = append(*out, adfNode{"type": "blockquote", "content": inner})
			}
		} else {
			e.blocks(b.children, ctx, out)
		}
	case "panel":
		inner := []any{}
		innerCtx := ctx
		if ctx == adfDoc {
			innerCtx = adfPanel
		}
		e.blocks(b.children, innerCtx, &inner)
		if ctx == adfDoc {
			if len(inner) == 0 {
				inner = append(inner, adfParagraph(nil))
			}
			*out = append(*out, adfNode{"type": "panel", "attrs": adfNode{"panelType": adfPanelKind(b.text)}, "content": inner})
		} else {
			*out = append(*out, inner...)
		}
	case "list":
		e.list(*b.list, ctx, out)
	case "table":
		if ctx == adfDoc {
			*out = append(*out, e.table(b.rows))
			return
		}
		for n, row := range b.rows {
			spans := []mdInline{}
			for k, cell := range row {
				if k > 0 {
					spans = append(spans, mdInline{text: " | "})
				}
				spans = append(spans, mdInlines(cell)...)
			}
			extra := []mdMark{}
			if n == 0 {
				extra = []mdMark{{kind: mdStrong}}
			}
			nodes := adfInlineNodes(spans, extra)
			if len(nodes) > 0 {
				*out = append(*out, adfParagraph(nodes))
			}
		}
	}
}
func (e *adfEmit) table(rows [][]string) adfNode {
	out := []any{}
	for n, row := range rows {
		kind := "tableCell"
		if n == 0 {
			kind = "tableHeader"
		}
		cells := []any{}
		for _, text := range row {
			cells = append(cells, adfNode{"type": kind, "attrs": adfNode{}, "content": []any{adfParagraph(adfInlineNodes(mdInlines(text), nil))}})
		}
		out = append(out, adfNode{"type": "tableRow", "content": cells})
	}
	return adfNode{"type": "table", "attrs": adfNode{"isNumberColumnEnabled": false, "layout": "default"}, "content": out}
}
func (e *adfEmit) list(list mdList, ctx adfCtx, out *[]any) {
	allTasks := true
	for _, it := range list.items {
		allTasks = allTasks && it.task != nil
	}
	if allTasks && !list.ordered && ctx == adfDoc {
		*out = append(*out, e.taskList(list))
		return
	}
	items := []any{}
	for _, it := range list.items {
		inner := []any{}
		e.blocks(it.blocks, adfListItem, &inner)
		opensOK := false
		if len(inner) > 0 {
			ty := adfString(adfObject(inner[0])["type"])
			opensOK = ty == "paragraph" || ty == "codeBlock"
		}
		if !opensOK {
			inner = append([]any{adfParagraph(nil)}, inner...)
		}
		if it.task != nil {
			text := "☐ "
			if *it.task {
				text = "☑ "
			}
			tick := adfNode{"type": "text", "text": text}
			first := adfObject(inner[0])
			if adfString(first["type"]) == "paragraph" {
				content := adfArray(first["content"])
				first["content"] = append([]any{tick}, content...)
			} else {
				inner = append([]any{adfParagraph([]any{tick})}, inner...)
			}
		}
		items = append(items, adfNode{"type": "listItem", "content": inner})
	}
	kind := "bulletList"
	if list.ordered {
		kind = "orderedList"
	}
	node := adfNode{"type": kind, "content": items}
	if list.ordered && list.start != 1 {
		node["attrs"] = adfNode{"order": list.start}
	}
	*out = append(*out, node)
}
func (e *adfEmit) taskList(list mdList) adfNode {
	listID := e.id("tasks")
	content := []any{}
	for _, it := range list.items {
		spans := []mdInline{}
		nested := []any{}
		for _, b := range it.blocks {
			tasks := b.kind == "list" && !b.list.ordered
			if tasks {
				for _, item := range b.list.items {
					tasks = tasks && item.task != nil
				}
			}
			if tasks {
				nested = append(nested, e.taskList(*b.list))
			} else {
				for _, line := range adfPlainLines(b) {
					if len(spans) > 0 {
						spans = append(spans, mdInline{br: true})
					}
					spans = append(spans, line...)
				}
			}
		}
		state := "TODO"
		if it.task != nil && *it.task {
			state = "DONE"
		}
		item := adfNode{"type": "taskItem", "attrs": adfNode{"localId": e.id("task"), "state": state}}
		nodes := adfInlineNodes(spans, nil)
		if len(nodes) > 0 {
			item["content"] = nodes
		}
		content = append(content, item)
		content = append(content, nested...)
	}
	return adfNode{"type": "taskList", "attrs": adfNode{"localId": listID}, "content": content}
}
func adfPlainLines(b mdBlock) [][]mdInline {
	out := [][]mdInline{}
	switch b.kind {
	case "heading":
		out = append(out, mdInlines(b.text))
	case "para":
		for _, l := range b.lines {
			out = append(out, mdInlines(strings.TrimSpace(l)))
		}
	case "code":
		for _, l := range strings.Split(b.text, "\n") {
			out = append(out, []mdInline{{text: l, marks: []mdMark{{kind: mdCode}}}})
		}
	case "rule":
	case "quote", "panel":
		for _, c := range b.children {
			out = append(out, adfPlainLines(c)...)
		}
	case "list":
		for _, it := range b.list.items {
			lines := [][]mdInline{}
			for _, c := range it.blocks {
				lines = append(lines, adfPlainLines(c)...)
			}
			for n, line := range lines {
				if n == 0 {
					bullet := "• "
					if it.task != nil {
						bullet = "☐ "
						if *it.task {
							bullet = "☑ "
						}
					}
					line = append([]mdInline{{text: bullet}}, line...)
				}
				out = append(out, line)
			}
		}
	case "table":
		for _, r := range b.rows {
			out = append(out, []mdInline{{text: strings.Join(r, " | ")}})
		}
	}
	return out
}
func adfPanelKind(kind string) string {
	switch kind {
	case "IMPORTANT":
		return "note"
	case "TIP", "SUCCESS":
		return "success"
	case "WARNING":
		return "warning"
	case "CAUTION", "DANGER", "ERROR":
		return "error"
	}
	return "info"
}
func MarkdownToADFUnchecked(md string) ADFDocument {
	e := adfEmit{}
	content := []any{}
	e.blocks(parseMDBlocks(normalizeMarkdown(md), 0), adfDoc, &content)
	return ADFDocument{"type": "doc", "version": 1, "content": content}
}
func MarkdownToADF(md string) (ADFDocument, error) {
	doc := MarkdownToADFUnchecked(md)
	if e := ValidateADF(doc); e != nil {
		return nil, invalid(fmt.Sprintf("the Markdown could not be converted to valid Jira ADF (%s); simplify the formatting around that element", e))
	}
	return doc, nil
}

func equalMDMarks(a, b []mdMark) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
