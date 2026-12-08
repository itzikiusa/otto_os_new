package htmlsyntax

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestBrowserCreationOrderAndClones(t *testing.T) {
	for _, tc := range []struct {
		html string
		want []string
	}{
		{`<table>A<div>B</div><tr><td>C</table>D`, []string{"html", "head", "body", "table", "div", "tbody", "tr", "td"}},
		{`<b><p>A</b>B</p>`, []string{"html", "head", "body", "b", "p", "b"}},
	} {
		doc, err := ParseDocument(context.Background(), tc.html)
		if err != nil {
			t.Fatal(err)
		}
		seen := map[*Node]bool{}
		var names []string
		for _, n := range doc.Created {
			if seen[n] {
				t.Fatal("node captured twice")
			}
			seen[n] = true
			if n.Type == ElementNode && n.Parent != nil {
				names = append(names, n.Data)
			}
		}
		if !reflect.DeepEqual(names, tc.want) {
			t.Fatalf("allocation order got %v want %v", names, tc.want)
		}
		var check func(*Node)
		check = func(n *Node) {
			if !seen[n] {
				t.Fatalf("uncaptured node %s", n.Data)
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				check(c)
			}
		}
		check(doc.Root)
	}
}
func TestBrowserSourceMathMLIntegration(t *testing.T) {
	doc, err := ParseDocument(context.Background(), `<math><annotation-xml encoding="text/html"><p>x</p></annotation-xml></math>`)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range doc.Created {
		if n.Type == ElementNode && n.Data == "p" {
			if n.Parent == nil || n.Parent.Data != "body" {
				t.Fatal("source ignores annotation-xml integration flag", n.Parent)
			}
			return
		}
	}
	t.Fatal("missing p")
}
func TestBrowserSourceFiveThousandDepth(t *testing.T) {
	doc, err := ParseDocument(context.Background(), strings.Repeat("<div>", 5000)+"deep"+strings.Repeat("</div>", 5000))
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, n := range doc.Created {
		if n.Type == ElementNode && n.Data == "div" {
			count++
		}
	}
	if count != 5000 {
		t.Fatal(count)
	}
}
func TestBrowserParseCancellationCause(t *testing.T) {
	cause := errors.New("reader closed")
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(cause)
	if _, err := ParseDocument(ctx, "<p>x"); !errors.Is(err, cause) {
		t.Fatal("lost cancellation cause", err)
	}
}

type progressContext struct {
	context.Context
	remaining int
	cause     error
}

func (c *progressContext) Err() error {
	c.remaining--
	if c.remaining <= 0 {
		return c.cause
	}
	return nil
}
func TestBrowserCancellationDuringTokenizerAndTreeProgress(t *testing.T) {
	for _, source := range []string{strings.Repeat("<b><i><div>x", 10000), "<p>" + strings.Repeat("x", 2<<20)} {
		cause := errors.New("stop parser progress")
		ctx := &progressContext{Context: context.Background(), remaining: 30, cause: cause}
		if doc, err := ParseDocument(ctx, source); doc != nil || !errors.Is(err, cause) {
			t.Fatal("cancellation did not abort with cause", err)
		}
	}
}
func TestBrowserAllReachableNodeKindsCaptured(t *testing.T) {
	for _, source := range []string{
		`<!--before--><!doctype html><html><!--head--><head><title>T</title></head><body><table>A<!--table--><b><p>x</b>y</p></table><template><div>t</div></template><svg><foreignObject><p>html</p></foreignObject></svg></body></html><!--after-->`,
		`<table><caption><b>x<tr><td><i>y</b>z</table>tail`,
		`<frameset><frame><!--frame--></frameset><!--done-->`,
	} {
		doc, err := ParseDocument(context.Background(), source)
		if err != nil {
			t.Fatal(err)
		}
		seen := map[*Node]bool{}
		for _, n := range doc.Created {
			if seen[n] {
				t.Fatal("duplicate allocation record")
			}
			seen[n] = true
		}
		stack := []*Node{doc.Root}
		for len(stack) > 0 {
			n := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if !seen[n] {
				t.Fatalf("uncaptured %v %q", n.Type, n.Data)
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				stack = append(stack, c)
			}
		}
	}
}
func TestUpstreamEntrypointKeepsItsOwnDepthAndIntegrationRules(t *testing.T) {
	if _, err := Parse(strings.NewReader(strings.Repeat("<div>", 600))); err == nil {
		t.Fatal("upstream Parse depth contract changed")
	}
	root, err := Parse(strings.NewReader(`<math><annotation-xml encoding="text/html"><p>x</p></annotation-xml></math>`))
	if err != nil {
		t.Fatal(err)
	}
	var walk func(*Node)
	found := false
	walk = func(n *Node) {
		if n.Type == ElementNode && n.Data == "p" {
			found = n.Parent != nil && n.Parent.Data == "annotation-xml"
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	if !found {
		t.Fatal("upstream MathML integration changed")
	}
}

func TestBrowserDetachedFilteringIsNotReachability(t *testing.T) {
	doc, err := ParseDocument(context.Background(), `<input type="hidden"><frameset><frame></frameset>`)
	if err != nil {
		t.Fatal(err)
	}
	var body, input *Node
	for _, n := range doc.Created {
		if n.Type == ElementNode && n.Data == "body" {
			body = n
		}
		if n.Type == ElementNode && n.Data == "input" {
			input = n
		}
	}
	if body == nil || body.Parent != nil || input == nil || input.Parent != body {
		t.Fatal("discarded body allocation or retained child lost")
	}
	for n := input; n != nil; n = n.Parent {
		if n == doc.Root {
			t.Fatal("fixture did not produce unreachable child")
		}
	}
	// The source query predicate still includes the child, since it has a
	// parent; replacing Created with a final DOM traversal would silently omit it.
	if input.Type != ElementNode || input.Parent == nil {
		t.Fatal("source parent predicate differs")
	}
}
