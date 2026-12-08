package htmlsyntax

import (
	"context"
	"io"
	"strings"
)

// Document retains allocation order separately from the final DOM. Source
// scraper selection filters Created nodes by ElementNode and Parent != nil;
// it does not substitute a reachability traversal for that predicate.
type Document struct {
	Root    *Node
	Created []*Node
}

// ParseDocument is the Browser source-compatible HTML tree builder. Other
// upstream entry points keep their upstream depth and integration behavior.
func ParseDocument(ctx context.Context, source string) (*Document, error) {
	if ctx == nil {
		panic("htmlsyntax: nil context")
	}
	var p *parser
	root, err := ParseWithOptions(contextReader{ctx, strings.NewReader(source)}, func(parser *parser) {
		p = parser
		p.browserCompatible = true
		p.parseContext = ctx
	})
	if err != nil {
		return nil, err
	}
	return &Document{Root: root, Created: p.created}, nil
}

type parseCanceled struct{ cause error }

func (p *parser) checkContext() {
	if p.parseContext != nil {
		if err := context.Cause(p.parseContext); err != nil {
			panic(parseCanceled{err})
		}
	}
}
func (p *parser) observe(n *Node) *Node {
	if p.browserCompatible {
		p.created = append(p.created, n)
	}
	return n
}
func (p *parser) htmlIntegrationPoint(n *Node) bool {
	// scraper's TreeSink ignores the MathML annotation-xml integration flag.
	// SVG integration points and the separate MathML text rules remain upstream.
	if p.browserCompatible && n.Namespace == "math" {
		return false
	}
	return htmlIntegrationPoint(n)
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextReader) Read(dst []byte) (int, error) {
	if err := context.Cause(r.ctx); err != nil {
		return 0, err
	}
	// Bound tokenizer refill work between cancellation checks, not input size.
	if len(dst) > 4096 {
		dst = dst[:4096]
	}
	return r.reader.Read(dst)
}
