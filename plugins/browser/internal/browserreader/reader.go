// Package browserreader extracts Reader text from an already-settled HTML document.
package browserreader

import (
	"bytes"
	"errors"
	"net/url"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
)

const (
	MaxHTMLBytes = 256 * 1024
	maxPageURL   = 8 * 1024
	maxMarkdown  = 384 * 1024
	maxLinkBytes = 64 * 1024
	maxLinkProof = 256
	maxLinks     = 200
	maxDepth     = 256
)

var errUnsupported = errors.New("document is outside the Browser reader worker contract")

type Input struct {
	HTML    string `json:"html"`
	PageURL string `json:"page_url"`
}

// Link records a URL guess so the host can check it with its own URL parser.
type Link struct {
	Href     string  `json:"href"`
	Resolved *string `json:"resolved"`
}

type Projection struct {
	Title    string `json:"title"`
	Markdown string `json:"markdown"`
	Links    []Link `json:"links"`
}

func Extract(in Input) (Projection, error) {
	if len(in.HTML) > MaxHTMLBytes || len(in.PageURL) > maxPageURL ||
		!utf8.ValidString(in.HTML) || strings.ContainsRune(in.HTML, 0) {
		return Projection{}, errUnsupported
	}
	base, err := url.Parse(in.PageURL)
	if err != nil || !webURL(base) || base.User != nil || base.RawQuery != "" || base.ForceQuery {
		return Projection{}, errUnsupported
	}
	document, err := html.Parse(strings.NewReader(in.HTML))
	if err != nil {
		return Projection{}, errUnsupported
	}

	title := ""
	foundTitle := false
	for node := document; node != nil; node = nextNode(node, document) {
		if node.Type != html.ElementNode {
			continue
		}
		// The parsers may represent template contents under different roots.
		if node.Data == "template" {
			return Projection{}, errUnsupported
		}
		if node.Data == "title" && !foundTitle {
			foundTitle = true
			title = nodeTitle(node)
		}
	}

	links := linkProjection{base: base, proof: []Link{}}
	var markdown writer
	links.walk(document, &markdown, 0)
	text := markdown.finish()
	if links.unsupported || len(text) > maxMarkdown {
		return Projection{}, errUnsupported
	}
	return Projection{Title: title, Markdown: text, Links: links.proof}, nil
}

func nextNode(node, root *html.Node) *html.Node {
	if node.FirstChild != nil {
		return node.FirstChild
	}
	for node != root {
		if node.NextSibling != nil {
			return node.NextSibling
		}
		node = node.Parent
	}
	return nil
}

func nodeTitle(title *html.Node) string {
	var out strings.Builder
	for node := title.FirstChild; node != nil; node = nextNode(node, title) {
		if node.Type != html.TextNode {
			continue
		}
		for _, word := range strings.Fields(node.Data) {
			if out.Len() > 0 {
				out.WriteByte(' ')
			}
			out.WriteString(word)
		}
	}
	return out.String()
}

func webURL(value *url.URL) bool {
	return value.Host != "" && (value.Scheme == "http" || value.Scheme == "https")
}

type linkProjection struct {
	base        *url.URL
	proof       []Link
	kept        int
	proofBytes  int
	unsupported bool
}

func (p *linkProjection) resolve(href string) *string {
	href = strings.TrimSpace(href)
	if href == "" || strings.HasPrefix(href, "#") || p.kept >= maxLinks {
		return nil
	}
	if len(p.proof) >= maxLinkProof || len(href) > maxLinkBytes-p.proofBytes {
		p.unsupported = true
		return nil
	}
	p.proofBytes += len(href)

	var resolved *string
	if ref, err := url.Parse(href); err == nil {
		value := p.base.ResolveReference(ref)
		if webURL(value) {
			absolute := value.String()
			if len(absolute) > maxLinkBytes-p.proofBytes {
				p.unsupported = true
				return nil
			}
			p.proofBytes += len(absolute)
			resolved = &absolute
		}
	}
	p.proof = append(p.proof, Link{Href: href, Resolved: resolved})
	return resolved
}

func (p *linkProjection) walk(node *html.Node, out *writer, depth int) {
	if depth > maxDepth || p.unsupported {
		return
	}
	switch node.Type {
	case html.TextNode:
		out.write(node.Data)
		return
	case html.ElementNode:
		tag := node.Data
		switch tag {
		case "script", "style", "nav", "footer", "header", "aside":
			return
		case "img":
			if value := attribute(node, "alt"); strings.TrimSpace(value) != "" {
				out.write(value)
			}
			return
		case "a":
			if value := p.resolve(attribute(node, "href")); value != nil {
				p.writeAnchor(node, out, depth, *value)
				return
			}
		}

		heading := len(tag) == 2 && tag[0] == 'h' && tag[1] >= '1' && tag[1] <= '6'
		switch {
		case heading:
			out.write("\n" + "######"[:int(tag[1]-'0')] + " ")
		case tag == "li":
			out.write("\n- ")
		case (tag == "td" || tag == "th") && followsCell(node):
			out.write(" | ")
		}
		p.children(node, out, depth)
		if heading || block(tag) || tag == "br" {
			out.write("\n")
		}
	default:
		p.children(node, out, depth)
	}
}

func (p *linkProjection) writeAnchor(node *html.Node, out *writer, depth int, href string) {
	var label writer
	p.children(node, &label, depth)
	words := strings.Fields(label.finish())
	if len(words) == 0 {
		return
	}
	p.kept++
	out.write("[")
	for index, word := range words {
		if index != 0 {
			out.write(" ")
		}
		out.write(linkText.Replace(word))
	}
	out.write("](<")
	out.write(href)
	out.write(">)")
}

var linkText = strings.NewReplacer("[", "\\[", "]", "\\]")

func (p *linkProjection) children(node *html.Node, out *writer, depth int) {
	for child := node.FirstChild; child != nil && !p.unsupported; child = child.NextSibling {
		p.walk(child, out, depth+1)
	}
}

func attribute(node *html.Node, key string) string {
	for _, attr := range node.Attr {
		if attr.Namespace == "" && attr.Key == key {
			return attr.Val
		}
	}
	return ""
}

func followsCell(node *html.Node) bool {
	for prev := node.PrevSibling; prev != nil; prev = prev.PrevSibling {
		if prev.Type == html.ElementNode && (prev.Data == "td" || prev.Data == "th") {
			return true
		}
	}
	return false
}

func block(tag string) bool {
	switch tag {
	case "p", "div", "li", "tr", "ul", "ol", "dl", "dt", "dd", "table", "section",
		"article", "main", "blockquote", "pre", "figure", "figcaption", "hr":
		return true
	default:
		return false
	}
}

type writer struct {
	out          strings.Builder
	line         bytes.Buffer
	pendingBlank bool
}

func (w *writer) write(text string) {
	for {
		line, rest, found := strings.Cut(text, "\n")
		w.line.WriteString(line)
		if !found {
			return
		}
		w.flush()
		text = rest
	}
}

func (w *writer) flush() {
	line := bytes.TrimSpace(w.line.Bytes())
	if len(line) == 0 {
		w.pendingBlank = w.out.Len() != 0
	} else {
		if w.out.Len() != 0 {
			w.out.WriteByte('\n')
			if w.pendingBlank {
				w.out.WriteByte('\n')
			}
		}
		w.out.Write(line)
		w.pendingBlank = false
	}
	w.line.Reset()
}

func (w *writer) finish() string {
	w.flush()
	return w.out.String()
}
