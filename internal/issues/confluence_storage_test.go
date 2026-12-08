package issues

import (
	"fmt"
	"hash/fnv"
	"strings"
	"testing"
)

func TestSourceConfluenceStorageReader(t *testing.T) {
	cases := []struct {
		name, input string
		yes, no     []string
	}{
		{"test_storage_to_markdown_basic", `<h2>Title</h2><p>Hello <a href="x">link</a></p><ul><li>a</li><li>b</li></ul>`, []string{"## Title", "[link](x)", "- a", "- b", "Hello"}, nil},
		{"test_storage_to_markdown_headings", "<h1>One</h1><h2>Two</h2><h3>Three</h3>", []string{"# One", "## Two", "### Three"}, nil},
		{"test_storage_to_markdown_entities", "<p>&amp; &lt;b&gt; &quot;hello&quot;</p>", []string{"& <b>", `"hello"`}, nil},
		{"test_storage_to_markdown_pre_code", "<pre><code>fn main() {}</code></pre>", []string{"```", "fn main()"}, nil},
		{"test_storage_to_markdown_table_basic", "<table><tr><th>Name</th><th>Age</th></tr><tr><td>Alice</td><td>30</td></tr><tr><td>Bob</td><td>25</td></tr></table>", []string{"| Name |", "| Age |", "| --- |", "| Alice |", "| Bob |", "| 30 |", "| 25 |"}, nil},
		{"storage_to_markdown_keeps_row_header_cells", "<table><tr><th>Field</th><th>Value</th></tr><tr><th>Status</th><td>Done</td></tr></table>", []string{"| Status | Done |"}, nil},
		{"test_storage_to_markdown_table_pipe_escaped", "<table><tr><th>A</th></tr><tr><td>a | b</td></tr></table>", []string{`a \| b`}, nil},
		{"test_storage_to_markdown_code_macro", `<ac:structured-macro ac:name="code"><ac:parameter ac:name="language">rust</ac:parameter><ac:plain-text-body>fn hello() {}</ac:plain-text-body></ac:structured-macro>`, []string{"```rust", "fn hello()", "```"}, nil},
		{"test_storage_to_markdown_code_macro_no_language", `<ac:structured-macro ac:name="code"><ac:plain-text-body>SELECT 1;</ac:plain-text-body></ac:structured-macro>`, []string{"```\n", "SELECT 1;"}, nil},
		{"test_storage_to_markdown_info_panel", `<ac:structured-macro ac:name="info"><ac:rich-text-body><p>This is informational text.</p></ac:rich-text-body></ac:structured-macro>`, []string{"> **", "INFO", "informational text"}, nil},
		{"test_storage_to_markdown_warning_panel", `<ac:structured-macro ac:name="warning"><ac:rich-text-body><p>Do not proceed.</p></ac:rich-text-body></ac:structured-macro>`, []string{"WARNING", "Do not proceed"}, nil},
		{"test_storage_to_markdown_unknown_macro_is_silent", `<p>Before</p><ac:structured-macro ac:name="fancy-widget"><ac:rich-text-body>hidden</ac:rich-text-body></ac:structured-macro><p>After</p>`, []string{"Before", "After"}, []string{"hidden"}},
		{"test_storage_to_markdown_image_with_attachment", `<ac:image><ri:attachment ri:filename="diagram.png"/></ac:image>`, []string{"![diagram.png](diagram.png)"}, nil},
		{"test_storage_to_markdown_image_self_closing", `<ac:image ri:filename="chart.svg"/>`, []string{"!["}, nil},
		{"code_macro_body_is_unwrapped_from_cdata", `<ac:structured-macro ac:name="code"><ac:parameter ac:name="language">rust</ac:parameter><ac:plain-text-body><![CDATA[let a = b[0]; // x < y]]></ac:plain-text-body></ac:structured-macro>`, []string{"```rust\nlet a = b[0]; // x < y\n```"}, []string{"CDATA"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := StorageToMarkdown(c.input)
			for _, s := range c.yes {
				if !strings.Contains(got, s) {
					t.Errorf("missing %q: %q", s, got)
				}
			}
			for _, s := range c.no {
				if strings.Contains(got, s) {
					t.Errorf("unexpected %q: %q", s, got)
				}
			}
		})
	}
}
func TestSourceConfluenceStorageUnicodeAndMalformed(t *testing.T) {
	for _, s := range []string{"✅ Done", "👍", "—", "“quoted”", "éé"} {
		if got := StorageToMarkdown("<p>" + s + "</p>"); !strings.Contains(got, s) {
			t.Fatal(got)
		}
	}
	if got := StorageToMarkdown("<p>a</p><table><tr><td>x</td>"); !strings.Contains(got, "| x |") {
		t.Fatal(got)
	}
	for _, s := range []string{"<table><tr><td>x</td></tr><tr><td>y", `<p>b</p><ac:image ac:alt="z"><ri:attachment ri:filename="f.png"`, "<ac:image"} {
		StorageToMarkdown(s)
	}
	n := 5000
	md := StorageToMarkdown(strings.Repeat(`<ac:structured-macro ac:name="info"><ac:rich-text-body>`, n) + "<p>deep &amp; nested</p>" + strings.Repeat("</ac:rich-text-body></ac:structured-macro>", n))
	if levels := strings.Count(md, "**ℹ INFO**"); levels < 1 || levels > 17 {
		t.Fatal(levels)
	}
}
func TestSourceConfluenceEntitiesAndLosses(t *testing.T) {
	for _, c := range [][2]string{{"&amp;lt;b&amp;gt;", "&lt;b&gt;"}, {"don&rsquo;t &#8217; &#x2019;", "don’t ’ ’"}, {"a &mdash; b&nbsp;c", "a — b c"}, {"AT&T & &bogus; &", "AT&T & &bogus; &"}} {
		if got := DecodeHTMLEntities(c[0]); got != c[1] {
			t.Fatalf("%q != %q", got, c[1])
		}
	}
	if got := StorageToMarkdown("<p>don&rsquo;t &amp;lt;tag&amp;gt;</p>"); got != "don’t &lt;tag&gt;" {
		t.Fatal(got)
	}
	if got := unwrapCDATA("<![CDATA[a]]]]><![CDATA[>b]]>"); got != "a]]>b" {
		t.Fatal(got)
	}
	if got := StorageLossyElements(`<p>x</p><ac:structured-macro ac:name="code"></ac:structured-macro><ac:structured-macro ac:name="info"></ac:structured-macro>`); len(got) != 0 {
		t.Fatal(got)
	}
	got := StorageLossyElements(`<p><ac:link><ri:user ri:account-id="1"/></ac:link></p><ac:structured-macro ac:name="toc"/><ac:structured-macro ac:name="jira"></ac:structured-macro><ac:structured-macro ac:name="toc"/><ac:image><ri:attachment ri:filename="a.png"/></ac:image>`)
	if strings.Join(got, "|") != "ac:image|ac:link|ri:user|toc macro|jira macro" {
		t.Fatal(got)
	}
}
func TestSourceConfluenceBigStorageGolden(t *testing.T) {
	var b strings.Builder
	for i := 0; b.Len() < 740*1024; i++ {
		fmt.Fprintf(&b, `<h2>Section %d — café ✅</h2><p>Para <strong>%d</strong> with <a href="https://x/%d">link</a> &amp; text.</p>`, i, i, i)
		switch i % 4 {
		case 0:
			fmt.Fprintf(&b, `<table><tbody><tr><th>K%d</th><th>V</th></tr><tr><td>a|%d</td><td><em>b</em></td></tr><TR><TD>c</TD><td>d</td></TR></tbody></table>`, i, i)
		case 1:
			fmt.Fprintf(&b, `<ac:structured-macro ac:name="code"><ac:parameter ac:name="language">rust</ac:parameter><ac:plain-text-body><![CDATA[fn f%d() {}]]></ac:plain-text-body></ac:structured-macro>`, i)
		case 2:
			fmt.Fprintf(&b, `<ac:image ac:width="200"><ri:attachment ri:filename="img%d.png" /></ac:image><ac:image ac:alt="x" />`, i)
		case 3:
			fmt.Fprintf(&b, `<ac:structured-macro ac:name="info"><ac:rich-text-body><p>Note %d 👍</p><ul><li>one</li><li>two</li></ul></ac:rich-text-body></ac:structured-macro><ac:structured-macro ac:name="status"><ac:parameter ac:name="title">done</ac:parameter></ac:structured-macro>`, i)
		}
	}
	got := StorageToMarkdown(b.String())
	h := fnv.New64a()
	h.Write([]byte(got))
	if len(got) != 333505 || h.Sum64() != 0xa4a8c847bd9f6fd2 {
		t.Fatalf("len=%d FNV=%x", len(got), h.Sum64())
	}
}
func TestConfluenceReaderLiteralAnglesAndPanelWhitespace(t *testing.T) {
	if got := storageStripTags("a > b <x>c</x>"); got != "a > b c" {
		t.Fatal(got)
	}
	got := StorageToMarkdown(`<ac:structured-macro ac:name="info"><ac:rich-text-body>  retained  </ac:rich-text-body></ac:structured-macro>`)
	if !strings.Contains(got, ">   retained  ") {
		t.Fatalf("source preserves panel body whitespace: %q", got)
	}
}
func TestConfluenceEmptyAttachmentFilenameIsPresent(t *testing.T) {
	if got := StorageToMarkdown(`<ac:image><ri:attachment ri:filename=""/></ac:image>`); got != "![]()" {
		t.Fatalf("source keeps present empty attr: %q", got)
	}
}
func TestConfluenceStatusUnicodeExpansionAndPanelLoneCR(t *testing.T) {
	if got := StorageToMarkdown(`<ac:structured-macro ac:name="status"><ac:parameter ac:name="title">Straße</ac:parameter></ac:structured-macro>`); !strings.Contains(got, "[STRASSE]") {
		t.Fatal(got)
	}
	if got := StorageToMarkdown("<ac:structured-macro ac:name=\"info\"><ac:rich-text-body>a\r</ac:rich-text-body></ac:structured-macro>"); !strings.Contains(got, "> a\r") {
		t.Fatalf("source lines preserves lone CR: %q", got)
	}
}
