package browser

// Test-only tree adapter: no CSS implementation or production parser switch.
import (
	"context"
	"errors"
	"io"
	html "otto/internal/htmlsyntax"
	"sort"
	"strings"
	"unicode/utf8"
)

func treeParseDocument(source string) *html.Node {
	doc, err := html.ParseDocument(context.Background(), source)
	if err != nil {
		panic(err)
	}
	return doc.Root
}
func treeExtractTitle(source string) string {
	var found *html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if found != nil {
			return
		}
		if n.Type == html.ElementNode && n.Data == "title" {
			found = n
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(treeParseDocument(source))
	if found == nil {
		return ""
	}
	var b strings.Builder
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(found)
	return strings.Join(strings.Fields(b.String()), " ")
}
func treeNoise(tag string) bool {
	switch tag {
	case "script", "style", "nav", "footer", "header", "aside":
		return true
	}
	return false
}
func treeEscapedText(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	return r.Replace(s)
}
func treeReadability(source string) string {
	var b strings.Builder
	var walk func(*html.Node, int)
	walk = func(n *html.Node, depth int) {
		if depth > 256 {
			return
		}
		switch n.Type {
		case html.ElementNode:
			if treeNoise(n.Data) {
				return
			}
			b.WriteByte('<')
			b.WriteString(n.Data)
			b.WriteByte('>')
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c, depth+1)
			}
			b.WriteString("</")
			b.WriteString(n.Data)
			b.WriteByte('>')
		case html.TextNode:
			b.WriteString(treeEscapedText(n.Data))
		default:
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c, depth+1)
			}
		}
	}
	walk(treeParseDocument(source), 0)
	return strings.TrimSpace(b.String())
}
func treeBlock(tag string) bool {
	switch tag {
	case "p", "div", "li", "tr", "ul", "ol", "dl", "dt", "dd", "table", "section", "article", "main", "blockquote", "pre", "figure", "figcaption", "hr":
		return true
	}
	return false
}
func treeFollowsCell(n *html.Node) bool {
	for p := n.PrevSibling; p != nil; p = p.PrevSibling {
		if p.Type == html.ElementNode && (p.Data == "td" || p.Data == "th") {
			return true
		}
	}
	return false
}
func treeHTMLToMarkdown(source string) string {
	var b strings.Builder
	var walk func(*html.Node, int)
	walk = func(n *html.Node, depth int) {
		if depth > 256 {
			return
		}
		switch n.Type {
		case html.ElementNode:
			tag := n.Data
			if tag == "script" || tag == "style" {
				return
			}
			heading := 0
			if len(tag) == 2 && tag[0] == 'h' && tag[1] >= '1' && tag[1] <= '6' {
				heading = int(tag[1] - '0')
			}
			if heading > 0 {
				b.WriteByte('\n')
				b.WriteString(strings.Repeat("#", heading))
				b.WriteByte(' ')
			} else if tag == "li" {
				b.WriteString("\n- ")
			} else if (tag == "td" || tag == "th") && treeFollowsCell(n) {
				b.WriteString(" | ")
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c, depth+1)
			}
			if heading > 0 || treeBlock(tag) {
				b.WriteByte('\n')
			}
			if tag == "br" {
				b.WriteByte('\n')
			}
		case html.TextNode:
			b.WriteString(n.Data)
		default:
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c, depth+1)
			}
		}
	}
	walk(treeParseDocument(source), 0)
	lines := []string{}
	for _, raw := range strings.Split(b.String(), "\n") {
		line := strings.TrimSpace(raw)
		if line != "" || len(lines) > 0 && lines[len(lines)-1] != "" {
			lines = append(lines, line)
		}
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return strings.Join(lines, "\n")
}

func treeUtf8Prefix(s string, cap int) string {
	if len(s) <= cap {
		return s
	}
	for cap > 0 && !utf8.RuneStart(s[cap]) {
		cap--
	}
	return s[:cap]
}
func treeBoundedNodeText(n *html.Node, cap int) string {
	var b strings.Builder
	full := false
	first := true
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if full {
			return
		}
		if n.Type == html.TextNode {
			if !first {
				b.WriteByte(' ')
			}
			first = false
			b.WriteString(n.Data)
			if b.Len() >= cap {
				full = true
				return
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return treeUtf8Prefix(b.String(), cap)
}

var treeCapErr = errors.New("query byte budget spent")

type treeCappedWriter struct {
	buf      []byte
	cap      int
	overflow bool
}

func (w *treeCappedWriter) Write(p []byte) (int, error) {
	room := w.cap - len(w.buf)
	if len(p) > room {
		w.buf = append(w.buf, p[:room]...)
		w.overflow = true
		return 0, treeCapErr
	}
	w.buf = append(w.buf, p...)
	return len(p), nil
}
func treeBoundedOuter(n *html.Node, cap int) string {
	w := &treeCappedWriter{cap: cap}
	_ = treeRenderOuter(w, n)
	s := string(w.buf)
	for !utf8.ValidString(s) && len(s) > 0 {
		s = s[:len(s)-1]
	}
	if w.overflow {
		s += QueryTruncationMarker
	}
	return s
}
func treeRenderOuter(w io.Writer, n *html.Node) error {
	write := func(s string) error { _, err := io.WriteString(w, s); return err }
	switch n.Type {
	case html.TextNode:
		raw := false
		if p := n.Parent; p != nil && p.Namespace == "" {
			switch p.Data {
			case "style", "script", "xmp", "iframe", "noembed", "noframes", "plaintext":
				raw = true
			}
		}
		s := n.Data
		if !raw {
			s = strings.NewReplacer("&", "&amp;", "\u00a0", "&nbsp;", "<", "&lt;", ">", "&gt;").Replace(s)
		}
		return write(s)
	case html.CommentNode:
		return write("<!--" + n.Data + "-->")
	case html.ElementNode:
		if err := write("<" + n.Data); err != nil {
			return err
		}
		attrs := append([]html.Attribute(nil), n.Attr...)
		sort.Slice(attrs, func(i, j int) bool {
			if attrs[i].Namespace != attrs[j].Namespace {
				return attrs[i].Namespace < attrs[j].Namespace
			}
			return attrs[i].Key < attrs[j].Key
		})
		for _, a := range attrs {
			key := a.Key
			if a.Namespace != "" {
				key = a.Namespace + ":" + key
			}
			v := strings.NewReplacer("&", "&amp;", "\u00a0", "&nbsp;", "\"", "&quot;", "<", "&lt;", ">", "&gt;").Replace(a.Val)
			if err := write(" " + key + "=\"" + v + "\""); err != nil {
				return err
			}
		}
		if err := write(">"); err != nil {
			return err
		}
		if n.Namespace == "" {
			switch n.Data {
			case "area", "base", "basefont", "bgsound", "link", "meta", "input", "embed", "param", "hr", "img", "br", "wbr", "source", "track", "col", "frame", "keygen":
				return nil
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if err := treeRenderOuter(w, c); err != nil {
				return err
			}
		}
		return write("</" + n.Data + ">")
	default:
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if err := treeRenderOuter(w, c); err != nil {
				return err
			}
		}
		return nil
	}
}
