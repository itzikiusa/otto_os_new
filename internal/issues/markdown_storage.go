package issues

import (
	"fmt"
	"strconv"
	"strings"
)

func storageEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	return r.Replace(s)
}
func storageEscapeAttr(s string) string {
	return strings.NewReplacer(`"`, "&quot;", "'", "&apos;").Replace(storageEscape(s))
}
func storageCDATA(s string) string {
	return "<![CDATA[" + strings.ReplaceAll(s, "]]>", "]]]]><![CDATA[>") + "]]>"
}
func storagePanel(kind string) string {
	switch kind {
	case "TIP", "SUCCESS":
		return "tip"
	case "IMPORTANT":
		return "note"
	case "WARNING", "CAUTION", "DANGER", "ERROR":
		return "warning"
	}
	return "info"
}
func storageInline(spans []mdInline, extra []mdMark, out *strings.Builder) {
	for _, s := range spans {
		if s.br {
			out.WriteString("<br />")
			continue
		}
		if s.text == "" {
			continue
		}
		marks := s.marks
		if !mdHasMark(marks, mdCode) {
			marks = withMDMarks(marks, extra)
		}
		close := []string{}
		for _, m := range marks {
			if m.kind == mdLink {
				out.WriteString(`<a href="` + storageEscapeAttr(m.href) + `">`)
				close = append(close, "</a>")
				break
			}
		}
		for _, m := range []struct {
			kind      int
			open, end string
		}{{mdStrong, "<strong>", "</strong>"}, {mdEm, "<em>", "</em>"}, {mdStrike, "<s>", "</s>"}, {mdCode, "<code>", "</code>"}} {
			if mdHasMark(marks, m.kind) {
				out.WriteString(m.open)
				close = append(close, m.end)
			}
		}
		out.WriteString(storageEscape(s.text))
		for i := len(close) - 1; i >= 0; i-- {
			out.WriteString(close[i])
		}
	}
}

type storageEmit struct{ tasks int }

func (e *storageEmit) blocks(blocks []mdBlock, out *strings.Builder) {
	for _, b := range blocks {
		e.block(b, out)
	}
}
func (e *storageEmit) block(b mdBlock, out *strings.Builder) {
	switch b.kind {
	case "heading":
		out.WriteString(fmt.Sprintf("<h%d>", b.level))
		storageInline(mdInlines(b.text), nil, out)
		out.WriteString(fmt.Sprintf("</h%d>", b.level))
	case "para":
		spans := mdParaSpans(b.lines)
		text := false
		for _, s := range spans {
			if !s.br && s.text != "" {
				text = true
				break
			}
		}
		if text {
			out.WriteString("<p>")
			storageInline(spans, nil, out)
			out.WriteString("</p>")
		}
	case "code":
		out.WriteString(`<ac:structured-macro ac:name="code">`)
		if b.lang != "" {
			out.WriteString(`<ac:parameter ac:name="language">` + storageEscape(asciiLower(b.lang)) + `</ac:parameter>`)
		}
		out.WriteString("<ac:plain-text-body>" + storageCDATA(b.text) + "</ac:plain-text-body></ac:structured-macro>")
	case "rule":
		out.WriteString("<hr />")
	case "quote":
		var inner strings.Builder
		e.blocks(b.children, &inner)
		if inner.Len() > 0 {
			out.WriteString("<blockquote>" + inner.String() + "</blockquote>")
		}
	case "panel":
		var inner strings.Builder
		e.blocks(b.children, &inner)
		out.WriteString(`<ac:structured-macro ac:name="` + storagePanel(b.text) + `"><ac:rich-text-body>` + inner.String() + `</ac:rich-text-body></ac:structured-macro>`)
	case "list":
		e.list(*b.list, out)
	case "table":
		out.WriteString("<table><tbody>")
		for i, row := range b.rows {
			tag := "td"
			if i == 0 {
				tag = "th"
			}
			out.WriteString("<tr>")
			for _, cell := range row {
				spans := mdInlines(cell)
				if len(spans) == 0 {
					out.WriteString("<" + tag + "><p /></" + tag + ">")
				} else {
					out.WriteString("<" + tag + "><p>")
					storageInline(spans, nil, out)
					out.WriteString("</p></" + tag + ">")
				}
			}
			out.WriteString("</tr>")
		}
		out.WriteString("</tbody></table>")
	}
}
func (e *storageEmit) itemBody(blocks []mdBlock, prefix string, out *strings.Builder) {
	out.WriteString(prefix)
	if len(blocks) > 0 && blocks[0].kind == "para" {
		storageInline(mdParaSpans(blocks[0].lines), nil, out)
		blocks = blocks[1:]
	}
	e.blocks(blocks, out)
}
func (e *storageEmit) list(list mdList, out *strings.Builder) {
	allTasks := len(list.items) > 0
	for _, it := range list.items {
		allTasks = allTasks && it.task != nil
	}
	if allTasks && !list.ordered {
		out.WriteString("<ac:task-list>")
		for _, it := range list.items {
			e.tasks++
			status := "incomplete"
			if *it.task {
				status = "complete"
			}
			out.WriteString("<ac:task><ac:task-id>" + strconv.Itoa(e.tasks) + "</ac:task-id><ac:task-status>" + status + "</ac:task-status><ac:task-body>")
			e.itemBody(it.blocks, "", out)
			out.WriteString("</ac:task-body></ac:task>")
		}
		out.WriteString("</ac:task-list>")
		return
	}
	if list.ordered {
		if list.start == 1 {
			out.WriteString("<ol>")
		} else {
			out.WriteString(`<ol start="` + strconv.FormatUint(list.start, 10) + `">`)
		}
	} else {
		out.WriteString("<ul>")
	}
	for _, it := range list.items {
		out.WriteString("<li>")
		prefix := ""
		if it.task != nil {
			prefix = "☐ "
			if *it.task {
				prefix = "☑ "
			}
		}
		e.itemBody(it.blocks, prefix, out)
		out.WriteString("</li>")
	}
	if list.ordered {
		out.WriteString("</ol>")
	} else {
		out.WriteString("</ul>")
	}
}
func MarkdownToStorageUnchecked(md string) string {
	var out strings.Builder
	e := storageEmit{}
	e.blocks(parseMDBlocks(normalizeMarkdown(md), 0), &out)
	return out.String()
}
func MarkdownToStorage(md string) (string, error) {
	out := MarkdownToStorageUnchecked(md)
	if e := ValidateStorage(out); e != nil {
		return "", invalid(fmt.Sprintf("the Markdown could not be converted to valid Confluence storage XHTML (%s); simplify the formatting around that element", e))
	}
	return out, nil
}
