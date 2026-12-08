package issues

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type storageAttr struct{ name, value string }
type storageNode struct {
	name, text string
	attrs      []storageAttr
	children   []*storageNode
}

func (n *storageNode) attr(key string) string {
	for _, a := range n.attrs {
		if a.name == key {
			return a.value
		}
	}
	return ""
}
func (n *storageNode) elements() []*storageNode {
	out := []*storageNode{}
	for _, c := range n.children {
		if c.name != "#text" {
			out = append(out, c)
		}
	}
	return out
}
func storageNameStart(c rune) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}
func storageNameChar(c rune) bool {
	return storageNameStart(c) || (c >= '0' && c <= '9') || strings.ContainsRune("-.:", c)
}
func storageEntity(s string) (string, int, error) {
	end := strings.IndexByte(s, ';')
	if end <= 0 || end > 32 {
		return "", 0, fmt.Errorf("a bare `&` (escape it as &amp;) near \"&%s\"", string([]rune(s)[:min(12, len([]rune(s)))]))
	}
	name := s[:end]
	decoded := ""
	if strings.HasPrefix(name, "#") {
		number := name[1:]
		base := 10
		if strings.HasPrefix(number, "x") || strings.HasPrefix(number, "X") {
			number = number[1:]
			base = 16
		}
		code, e := strconv.ParseUint(number, base, 32)
		if e != nil || code > utf8.MaxRune || (code >= 0xd800 && code <= 0xdfff) {
			return "", 0, fmt.Errorf("bad character reference &%s;", name)
		}
		decoded = string(rune(code))
	} else {
		for _, c := range name {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
				return "", 0, fmt.Errorf("bad entity &%s;", name)
			}
		}
		switch name {
		case "amp":
			decoded = "&"
		case "lt":
			decoded = "<"
		case "gt":
			decoded = ">"
		case "quot":
			decoded = `"`
		case "apos":
			decoded = "'"
		default:
			decoded = " "
		}
	}
	return decoded, end + 1, nil
}
func storageDecode(s string) (string, error) {
	var out strings.Builder
	for {
		p := strings.IndexByte(s, '&')
		if p < 0 {
			out.WriteString(s)
			return out.String(), nil
		}
		out.WriteString(s[:p])
		d, n, e := storageEntity(s[p+1:])
		if e != nil {
			return "", e
		}
		out.WriteString(d)
		s = s[p+1+n:]
	}
}
func storageTagEnd(s string) int {
	quote := rune(0)
	for i, c := range s {
		if i == 0 {
			continue
		}
		if quote == 0 && (c == '"' || c == '\'') {
			quote = c
		} else if quote != 0 && c == quote {
			quote = 0
		} else if quote == 0 && c == '>' {
			return i
		} else if quote == 0 && c == '<' {
			return -1
		}
	}
	return -1
}
func storageAttrs(s, tag string) ([]storageAttr, error) {
	attrs := []storageAttr{}
	for {
		trimmed := strings.TrimLeftFunc(s, unicode.IsSpace)
		if trimmed == "" {
			return attrs, nil
		}
		if len(trimmed) == len(s) {
			return nil, fmt.Errorf("attributes of <%s> must be separated by spaces", tag)
		}
		s = trimmed
		eq := strings.IndexByte(s, '=')
		if eq < 0 {
			return nil, fmt.Errorf("attribute without a value in <%s>", tag)
		}
		name := strings.TrimRightFunc(s[:eq], unicode.IsSpace)
		first, _ := utf8.DecodeRuneInString(name)
		valid := storageNameStart(first)
		for _, c := range name {
			valid = valid && storageNameChar(c)
		}
		if !valid {
			return nil, fmt.Errorf("bad attribute name `%s` in <%s>", name, tag)
		}
		after := strings.TrimLeftFunc(s[eq+1:], unicode.IsSpace)
		if len(after) == 0 || (after[0] != '"' && after[0] != '\'') {
			return nil, fmt.Errorf("unquoted value for %s in <%s>", name, tag)
		}
		q := after[0]
		end := strings.IndexByte(after[1:], q)
		if end < 0 {
			return nil, fmt.Errorf("unterminated value for %s in <%s>", name, tag)
		}
		raw := after[1 : 1+end]
		if strings.Contains(raw, "<") {
			return nil, fmt.Errorf("a raw `<` in the value of %s in <%s> (escape it as &lt;)", name, tag)
		}
		value, e := storageDecode(raw)
		if e != nil {
			return nil, e
		}
		for _, a := range attrs {
			if a.name == name {
				return nil, fmt.Errorf("duplicate attribute %s in <%s>", name, tag)
			}
		}
		attrs = append(attrs, storageAttr{name, value})
		s = after[end+2:]
	}
}
func parseStorage(xhtml string) (*storageNode, error) {
	root := &storageNode{name: "#root"}
	stack := []*storageNode{root}
	appendText := func(text string) {
		n := stack[len(stack)-1]
		n.children = append(n.children, &storageNode{name: "#text", text: text})
	}
	for i := 0; i < len(xhtml); {
		rest := xhtml[i:]
		if rest[0] != '<' {
			end := strings.IndexByte(rest, '<')
			if end < 0 {
				end = len(rest)
			}
			raw := rest[:end]
			if strings.Contains(raw, "]]>") {
				return nil, fmt.Errorf("a stray `]]>` in text")
			}
			text, e := storageDecode(raw)
			if e != nil {
				return nil, e
			}
			appendText(text)
			i += end
			continue
		}
		if strings.HasPrefix(rest, "<![CDATA[") {
			body := rest[9:]
			end := strings.Index(body, "]]>")
			if end < 0 {
				return nil, fmt.Errorf("an unterminated CDATA section")
			}
			appendText(body[:end])
			i += 9 + end + 3
			continue
		}
		if strings.HasPrefix(rest, "<!--") {
			end := strings.Index(rest[4:], "-->")
			if end < 0 {
				return nil, fmt.Errorf("an unterminated comment")
			}
			i += 4 + end + 3
			continue
		}
		if strings.HasPrefix(rest, "<!") || strings.HasPrefix(rest, "<?") {
			return nil, fmt.Errorf("a DOCTYPE / processing instruction is not allowed in a body")
		}
		close := storageTagEnd(rest)
		if close < 0 {
			return nil, fmt.Errorf("an unterminated tag")
		}
		tag := rest[1:close]
		i += close + 1
		if strings.HasPrefix(tag, "/") {
			name := strings.TrimRightFunc(tag[1:], unicode.IsSpace)
			if len(stack) == 1 {
				return nil, fmt.Errorf("`</%s>` closes nothing", name)
			}
			open := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if open.name != name {
				return nil, fmt.Errorf("`</%s>` closes `<%s>`", name, open.name)
			}
			parent := stack[len(stack)-1]
			parent.children = append(parent.children, open)
			continue
		}
		selfClosing := strings.HasSuffix(tag, "/")
		if selfClosing {
			tag = tag[:len(tag)-1]
		}
		nameLen := len(tag)
		for n, c := range tag {
			if !storageNameChar(c) {
				nameLen = n
				break
			}
		}
		name := tag[:nameLen]
		first, _ := utf8.DecodeRuneInString(name)
		if !storageNameStart(first) {
			return nil, fmt.Errorf("a bad tag name in `<%s>`", tag)
		}
		attrs, e := storageAttrs(tag[nameLen:], name)
		if e != nil {
			return nil, e
		}
		node := &storageNode{name: name, attrs: attrs}
		if selfClosing {
			parent := stack[len(stack)-1]
			parent.children = append(parent.children, node)
		} else {
			if len(stack) > 256 {
				return nil, fmt.Errorf("the body nests too deeply (more than 256 levels)")
			}
			stack = append(stack, node)
		}
	}
	if len(stack) > 1 {
		open := []string{}
		for _, n := range stack[1:] {
			open = append(open, "<"+n.name+">")
		}
		return nil, fmt.Errorf("unclosed %s", strings.Join(open, " "))
	}
	return root, nil
}
func CheckWellFormed(xhtml string) error { _, e := parseStorage(xhtml); return e }

var storageInlineNames = []string{"strong", "em", "s", "code", "a", "br", "u", "sub", "sup", "span"}
var storageBlockNames = []string{"p", "h1", "h2", "h3", "h4", "h5", "h6", "ul", "ol", "table", "blockquote", "hr", "ac:structured-macro", "ac:task-list"}
var storageStructuralNames = []string{"li", "tbody", "thead", "tr", "th", "td", "colgroup", "col", "ac:parameter", "ac:plain-text-body", "ac:rich-text-body", "ac:task", "ac:task-id", "ac:task-status", "ac:task-body"}

func containsString(v []string, s string) bool {
	for _, a := range v {
		if a == s {
			return true
		}
	}
	return false
}
func storageOnlyChildren(name string) []string {
	switch name {
	case "ul", "ol":
		return []string{"li"}
	case "table":
		return []string{"tbody", "thead", "colgroup"}
	case "tbody", "thead":
		return []string{"tr"}
	case "colgroup":
		return []string{"col"}
	case "tr":
		return []string{"th", "td"}
	case "ac:task-list":
		return []string{"ac:task"}
	case "ac:task":
		return []string{"ac:task-id", "ac:task-status", "ac:task-body"}
	case "ac:structured-macro":
		return []string{"ac:parameter", "ac:plain-text-body", "ac:rich-text-body"}
	}
	return nil
}
func storageRules(n *storageNode, parent, path string) error {
	name := n.name
	here := path + " > " + name
	if !containsString(storageInlineNames, name) && !containsString(storageBlockNames, name) && !containsString(storageStructuralNames, name) {
		return fmt.Errorf("%s: element <%s> is not allowed", here, name)
	}
	parentInline := containsString(storageInlineNames, parent) || containsString([]string{"p", "h1", "h2", "h3", "h4", "h5", "h6"}, parent)
	if parentInline && containsString(storageBlockNames, name) {
		return fmt.Errorf("%s: block <%s> inside <%s>", here, name, parent)
	}
	if containsString(storageStructuralNames, name) && !containsString(storageOnlyChildren(parent), name) {
		return fmt.Errorf("%s: <%s> must not be inside <%s>", here, name, parent)
	}
	if allowed := storageOnlyChildren(name); allowed != nil {
		for _, c := range n.children {
			if c.name == "#text" && !mdBlank(c.text) && name != "ac:structured-macro" {
				return fmt.Errorf("%s: text directly inside <%s>", here, name)
			}
			if c.name != "#text" && !containsString(allowed, c.name) {
				return fmt.Errorf("%s: <%s> is not allowed inside <%s>", here, c.name, name)
			}
		}
	}
	switch name {
	case "br", "hr", "col":
		if len(n.children) != 0 {
			return fmt.Errorf("%s: <%s> must be empty (<%s />)", here, name, name)
		}
	case "a":
		if n.attr("href") == "" {
			return fmt.Errorf("%s: a link needs href", here)
		}
	case "ac:structured-macro":
		m := n.attr("ac:name")
		if !containsString([]string{"code", "info", "tip", "note", "warning"}, m) {
			return fmt.Errorf("%s: unknown macro \"%s\"", here, m)
		}
		body := "ac:rich-text-body"
		if m == "code" {
			body = "ac:plain-text-body"
		}
		count := 0
		for _, c := range n.elements() {
			if c.name == body {
				count++
			}
		}
		if count != 1 {
			return fmt.Errorf("%s: the %s macro needs exactly one <%s>", here, m, body)
		}
	case "ac:task":
		status := ""
		for _, c := range n.elements() {
			if c.name == "ac:task-status" {
				status = storageTextOf(c)
				break
			}
		}
		if status != "complete" && status != "incomplete" {
			return fmt.Errorf("%s: task status must be complete or incomplete, not \"%s\"", here, status)
		}
	}
	for _, c := range n.elements() {
		if e := storageRules(c, name, here); e != nil {
			return e
		}
	}
	return nil
}
func ValidateStorage(xhtml string) error {
	root, e := parseStorage(xhtml)
	if e != nil {
		return e
	}
	for _, c := range root.elements() {
		if e := storageRules(c, "#root", "body"); e != nil {
			return e
		}
	}
	return nil
}
func storageCollectText(n *storageNode, out *strings.Builder) {
	if n.name == "#text" {
		out.WriteString(n.text)
		return
	}
	if containsString([]string{"ac:parameter", "ac:task-id", "ac:task-status"}, n.name) {
		return
	}
	for _, c := range n.children {
		storageCollectText(c, out)
	}
	if !containsString(storageInlineNames, n.name) || n.name == "br" {
		out.WriteByte(' ')
	}
}
func storageTextOf(n *storageNode) string {
	var out strings.Builder
	for _, c := range n.children {
		storageCollectText(c, &out)
	}
	return strings.TrimSpace(out.String())
}
func StoragePlainText(xhtml string) string {
	root, e := parseStorage(xhtml)
	if e != nil {
		return ""
	}
	var out strings.Builder
	storageCollectText(root, &out)
	return strings.Join(strings.Fields(out.String()), " ")
}
func StorageOutline(xhtml string) []string {
	root, e := parseStorage(xhtml)
	if e != nil {
		return []string{"unparseable"}
	}
	out := []string{}
	for _, c := range root.elements() {
		storageNodeOutline(c, &out)
	}
	return out
}
func storageNodeOutline(n *storageNode, out *[]string) {
	name := n.name
	count := func(child string) int {
		nChildren := 0
		for _, c := range n.elements() {
			if c.name == child {
				nChildren++
			}
		}
		return nChildren
	}
	switch name {
	case "h1", "h2", "h3", "h4", "h5", "h6":
		*out = append(*out, "heading:"+name[1:])
	case "ul":
		*out = append(*out, fmt.Sprintf("bulletList[%d]", count("li")))
	case "ol":
		*out = append(*out, fmt.Sprintf("orderedList[%d]", count("li")))
	case "ac:task-list":
		*out = append(*out, fmt.Sprintf("taskList[%d]", count("ac:task")))
	case "blockquote":
		*out = append(*out, "blockquote")
	case "hr":
		*out = append(*out, "rule")
	case "table":
		rows := []*storageNode{}
		for _, c := range n.elements() {
			if c.name == "tr" {
				rows = append(rows, c)
			} else {
				for _, r := range c.elements() {
					if r.name == "tr" {
						rows = append(rows, r)
					}
				}
			}
		}
		first := []*storageNode{}
		if len(rows) > 0 {
			first = rows[0].elements()
		}
		header := len(first) > 0
		for _, c := range first {
			header = header && c.name == "th"
		}
		suffix := ""
		if header {
			suffix = ",header"
		}
		*out = append(*out, fmt.Sprintf("table[%dx%d%s]", len(rows), len(first), suffix))
	case "ac:structured-macro":
		m := n.attr("ac:name")
		switch m {
		case "code":
			lang := ""
			for _, c := range n.elements() {
				if c.name == "ac:parameter" && c.attr("ac:name") == "language" {
					lang = storageTextOf(c)
					break
				}
			}
			*out = append(*out, "code:"+asciiLower(lang))
		case "info", "tip", "note", "warning":
			*out = append(*out, "panel:"+m)
		default:
			*out = append(*out, "macro:"+m)
		}
	}
	for _, c := range n.elements() {
		storageNodeOutline(c, out)
	}
}
