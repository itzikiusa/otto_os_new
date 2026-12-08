package browser

import (
	"strings"
	"testing"
)

// Exact seven source extract.rs189..260 inputs and assertion intent, through
// the test-only Go tree adapter. This is not a production parser certification.
func TestGoTreeOriginalSourceExtractionCases(t *testing.T) {
	t.Run("markdown_strips_scripts_and_keeps_headings", func(t *testing.T) {
		html := `<html><head><script>evil()</script></head><body><h1>Title</h1><p>Body</p></body></html>`
		md := treeHTMLToMarkdown(html)
		if !(strings.Contains(md, "# Title") && strings.Contains(md, "Body") && !strings.Contains(md, "evil")) {
			t.Fatal(md)
		}
	})
	t.Run("markdown_keeps_list_items", func(t *testing.T) {
		md := treeHTMLToMarkdown(`<ul><li>One</li><li>Two</li></ul>`)
		if !(strings.Contains(md, "- One") && strings.Contains(md, "- Two")) {
			t.Fatal(md)
		}
	})
	t.Run("readability_drops_nav_and_footer", func(t *testing.T) {
		cleaned := treeReadability(`<body><nav>Home | About</nav><article><h1>Story</h1><p>Text</p></article><footer>© 2026</footer></body>`)
		if !(strings.Contains(cleaned, "Story") && strings.Contains(cleaned, "Text")) {
			t.Fatal(cleaned)
		}
		if !(!strings.Contains(cleaned, "Home") && !strings.Contains(cleaned, "2026")) {
			t.Fatal(cleaned)
		}
	})
	t.Run("readability_output_still_converts_to_markdown", func(t *testing.T) {
		md := treeHTMLToMarkdown(treeReadability(`<body><header>Nav</header><article><h2>Headline</h2><p>Paragraph text</p></article></body>`))
		if !(strings.Contains(md, "## Headline") && strings.Contains(md, "Paragraph text") && !strings.Contains(md, "Nav")) {
			t.Fatal(md)
		}
	})
	t.Run("escaped_markup_in_page_text_survives_readability", func(t *testing.T) {
		md := treeHTMLToMarkdown(treeReadability(`<body><p>Use &lt;div&gt;hi&lt;/div&gt; &amp; &lt;script&gt;x()&lt;/script&gt;</p></body>`))
		if !strings.Contains(md, "<div>hi</div>") {
			t.Fatal(md)
		}
		if !strings.Contains(md, "<script>x()</script>") {
			t.Fatal(md)
		}
		if !strings.Contains(md, " & ") {
			t.Fatal(md)
		}
	})
	t.Run("table_cells_stay_separated_and_blocks_break", func(t *testing.T) {
		md := treeHTMLToMarkdown(`<table><tr><th>Name</th><th>Age</th></tr><tr><td>Ada</td><td>36</td></tr></table><blockquote>Quote</blockquote><section>Next</section>`)
		if !strings.Contains(md, "Name | Age") {
			t.Fatal(md)
		}
		if !strings.Contains(md, "Ada | 36") {
			t.Fatal(md)
		}
		if !strings.Contains(md, "Quote\nNext") {
			t.Fatal(md)
		}
	})
	t.Run("deeply_nested_html_does_not_blow_the_stack", func(t *testing.T) {
		html := "<body>" + strings.Repeat("<div>", 5000) + "<h1>Deep</h1>" + strings.Repeat("</div>", 5000) + "</body>"
		_ = treeHTMLToMarkdown(html)
		_ = treeReadability(html)
	})
}
