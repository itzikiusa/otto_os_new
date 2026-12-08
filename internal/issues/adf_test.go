package issues

import (
	"reflect"
	"strings"
	"testing"
)

func TestSourceTextToADFNeverEmitsEmptyTextNodes(t *testing.T) {
	doc := TextToADF("a\n   \nb")
	texts := []string{}
	for _, node := range adfArray(adfObject(adfArray(doc["content"])[0])["content"]) {
		if text, ok := adfObject(node)["text"].(string); ok {
			texts = append(texts, text)
		}
	}
	if !reflect.DeepEqual(texts, []string{"a", "b"}) {
		t.Fatal(texts)
	}
}
func TestSourceLossyADFNodesFoundAnywhere(t *testing.T) {
	doc := adoc(ap(at("hi "), j{"type": "mention", "attrs": j{"id": "1", "text": "@Ann"}}, j{"type": "emoji", "attrs": j{"shortName": ":+1:"}}), an("mediaSingle", j{"type": "media", "attrs": j{"id": "x", "type": "file"}}), an("bulletList", an("listItem", ap(j{"type": "mention", "attrs": j{"id": "2"}}))))
	if got := ADFLossyNodes(doc); !reflect.DeepEqual(got, []string{"mention", "emoji", "mediaSingle", "media"}) {
		t.Fatal(got)
	}
	if got := ADFLossyNodes(TextToADF("just text\n\n- a bullet")); len(got) != 0 {
		t.Fatal(got)
	}
	if got := ADFLossyNodes(nil); len(got) != 0 {
		t.Fatal(got)
	}
}
func TestSourceTextToADFStructure(t *testing.T) {
	doc := TextToADF("Hello world")
	if doc["type"] != "doc" || doc["version"] != 1 {
		t.Fatal(doc)
	}
	if _, ok := doc["content"].([]any); !ok {
		t.Fatal(doc)
	}
}
func TestSourceTextToADFTwoParagraphs(t *testing.T) {
	content := adfArray(TextToADF("First paragraph\n\nSecond paragraph")["content"])
	if len(content) != 2 {
		t.Fatal(content)
	}
	for i, text := range []string{"First paragraph", "Second paragraph"} {
		node := adfObject(content[i])
		if node["type"] != "paragraph" || adfObject(adfArray(node["content"])[0])["text"] != text {
			t.Fatal(node)
		}
	}
}
func TestSourceTextToADFBulletLines(t *testing.T) {
	content := adfArray(TextToADF("- Item one\n- Item two\n- Item three")["content"])
	if len(content) != 1 || adfObject(content[0])["type"] != "bulletList" {
		t.Fatal(content)
	}
	items := adfArray(adfObject(content[0])["content"])
	if len(items) != 3 {
		t.Fatal(items)
	}
	for i, text := range []string{"Item one", "Item two", "Item three"} {
		item := adfObject(items[i])
		if item["type"] != "listItem" {
			t.Fatal(item)
		}
		node := adfObject(adfArray(item["content"])[0])
		if adfObject(adfArray(node["content"])[0])["text"] != text {
			t.Fatal(node)
		}
	}
}
func TestSourceTextToADFParagraphPlusBullet(t *testing.T) {
	content := adfArray(TextToADF("Intro text\n\n- Bullet A\n- Bullet B")["content"])
	if len(content) != 2 || adfObject(content[0])["type"] != "paragraph" || adfObject(content[1])["type"] != "bulletList" {
		t.Fatal(content)
	}
	items := adfArray(adfObject(content[1])["content"])
	if len(items) != 2 {
		t.Fatal(items)
	}
	for i, text := range []string{"Bullet A", "Bullet B"} {
		node := adfObject(adfArray(adfObject(items[i])["content"])[0])
		if adfObject(adfArray(node["content"])[0])["text"] != text {
			t.Fatal(node)
		}
	}
}
func TestSourceTextToADFMixedParagraphAndBulletsInOneChunk(t *testing.T) {
	content := adfArray(TextToADF("Header line\n- Bullet one\n- Bullet two")["content"])
	if len(content) < 2 || adfObject(content[0])["type"] != "paragraph" || adfObject(content[1])["type"] != "bulletList" {
		t.Fatal(content)
	}
}
func markdownContains(t *testing.T, doc any, wants ...string) {
	t.Helper()
	md := ADFToMarkdown(doc)
	for _, want := range wants {
		if !strings.Contains(md, want) {
			t.Fatalf("lost%q:%q", want, md)
		}
	}
}
func TestSourceADFToMarkdownHeading(t *testing.T) {
	markdownContains(t, adoc(ah(2, "My Heading")), "## My Heading")
}
func TestSourceADFToMarkdownParagraph(t *testing.T) {
	markdownContains(t, adoc(ap(at("Hello world"))), "Hello world")
}
func TestSourceADFToMarkdownLink(t *testing.T) {
	markdownContains(t, adoc(ap(atm("click here", al("https://example.com")))), "[click here](https://example.com)")
}
func TestSourceADFToMarkdownBulletList(t *testing.T) {
	markdownContains(t, adoc(an("bulletList", an("listItem", ap(at("Alpha"))), an("listItem", ap(at("Beta"))))), "- Alpha", "- Beta")
}
func TestSourceADFToMarkdownStrongAndEm(t *testing.T) {
	markdownContains(t, adoc(ap(atm("bold", am("strong")), at(" and "), atm("italic", am("em")))), "**bold**", "_italic_")
}
func TestSourceADFToMarkdownCodeBlock(t *testing.T) {
	markdownContains(t, adoc(acode("rust", "fn main() {}")), "```rust", "fn main() {}", "```")
}
func TestSourceADFToMarkdownUnknownNodeSkipsGracefully(t *testing.T) {
	markdownContains(t, adoc(an("someUnknownNode", at("inner text"))), "inner text")
}
func TestSourceRoundTripParagraphsAndBullets(t *testing.T) {
	markdownContains(t, TextToADF("First para\n\nSecond para\n\n- Alpha\n- Beta"), "First para", "Second para", "- Alpha", "- Beta")
}
func TestSourceComplexADFHeadingParagraphLinkBulletList(t *testing.T) {
	markdownContains(t, adoc(ah(1, "Summary"), ap(at("See "), atm("the docs", al("https://docs.example.com")), at(" for details.")), an("bulletList", an("listItem", ap(at("Point one"))), an("listItem", ap(at("Point two"))))), "# Summary", "[the docs](https://docs.example.com)", "for details.", "- Point one", "- Point two")
}
func TestADFReaderSourceRenderingQuirks(t *testing.T) {
	ordered := an("orderedList", an("listItem", ap(at("a"))), an("listItem", ap(at("b"))))
	ordered["attrs"] = j{"order": 9}
	if got := ADFToMarkdown(adoc(ordered)); got != "1. a\n2. b" {
		t.Fatal(got)
	}
	if got := ADFToMarkdown(adoc(ap(atm("text", am("strike"))))); got != "text" {
		t.Fatal("source strike ignored", got)
	}
}
