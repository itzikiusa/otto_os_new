package issues

import (
	"strings"
	"testing"
)

// The older in-module source regression assertions remain in addition to the
// full-document md_storage goldens; none are replaced by timing thresholds.
func TestSourceConfluenceMarkdownAssertions(t *testing.T) {
	for _, c := range []struct {
		name, md string
		yes, no  []string
	}{
		{"basic", "## H\npara\n- one", []string{"<h2>", "</h2>", "<p>", "<ul>", "<li>"}, nil},
		{"headings", "# A\n## B\n### C", []string{"<h1>A</h1>", "<h2>B</h2>", "<h3>C</h3>"}, nil},
		{"list", "- one\n- two\n- three", []string{"<ul>", "</ul>", "<li>one</li>", "<li>two</li>"}, nil},
		{"ordered_list", "1. first\n2. second", []string{"<ol>", "</ol>", "<li>first</li>"}, nil},
		{"fenced_code", "```\nlet x = 1;\n```", []string{`<ac:structured-macro ac:name="code">`, "<![CDATA[let x = 1;]]>", "let x = 1;"}, nil},
		{"link", "[click here](https://example.com)", []string{`<a href="https://example.com">click here</a>`}, nil},
		{"escapes_xml", "A & B < C > D", []string{"&amp;", "&lt;", "&gt;"}, nil},
		{"href_quotes", "see [x](https://e.x/?q=\"a\")", []string{`href="https://e.x/?q=&quot;a&quot;"`}, nil},
		{"controls", "red \x1b[31mtext\x00", []string{"red [31mtext"}, []string{"\x1b", "\x00"}},
		{"unicode_bold", "a — **bold** tail", []string{"<strong>bold</strong>"}, nil},
		{"unicode_code", "→ `code` →", []string{"<code>code</code>"}, nil},
		{"unicode_link", "[→t](http://u/—) x", []string{`<a href="http://u/—">→t</a>`}, nil},
		{"pipe_tables", "| TC ID | Expected | Verdict |\n|:---|:---|---:|\n| TC-1 | `qual_expired` | ok |\n| TC-2 | **bold** | no |\n\nafter", []string{"<table><tbody>", "<th><p>TC ID</p></th>", "<td><p><code>qual_expired</code></p></td>", "<td><p><strong>bold</strong></p></td>", "</tbody></table>", "<p>after</p>"}, []string{"<p>| TC-1"}},
		{"ragged_table", "| a | b |\n|---|---|\n| only |", []string{"<td><p>only</p></td><td><p /></td>"}, nil},
		{"not_table", "| not a table", nil, []string{"<table"}},
		{"rules", "a\n\n---\n\nb", []string{"<hr />"}, []string{"<p>---</p>"}},
		{"deep_headings", "#### TC-AU03 - title\n##### deeper\n###### deepest", []string{"<h4>TC-AU03 - title</h4>", "<h5>deeper</h5>", "<h6>deepest</h6>"}, []string{"####"}},
		{"quotes", "> **NOT READY.** line one\n> line two\n\nafter", []string{"<blockquote>", "line one<br />line two", "<strong>NOT READY.</strong>", "</blockquote>", "<p>after</p>"}, []string{"&gt; line two"}},
		{"delimiter", "| a |\n|---|\n| v |", []string{"<th><p>a</p></th>"}, []string{"<hr />"}},
		{"tasks", "- [ ] seed player `42`\n- [x] done step\n\nafter", []string{"<ac:task-list>", "<ac:task-status>incomplete</ac:task-status>", "<ac:task-status>complete</ac:task-status>", "<code>42</code>", "<p>after</p>"}, []string{"[ ]"}},
		{"alert", "> [!WARNING]\n> **NOT READY** - 3 items\n\nx", []string{`ac:name="warning"`, "<strong>NOT READY</strong>"}, []string{"[!WARNING]"}},
		{"plain_quote", "> just a quote", []string{"<blockquote>"}, []string{"ac:structured-macro"}},
		{"plain_bullet", "- plain bullet", []string{"<ul><li>"}, []string{"ac:task"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, e := MarkdownToStorage(c.md)
			if e != nil {
				t.Fatal(e)
			}
			for _, s := range c.yes {
				if !strings.Contains(out, s) {
					t.Fatal("missing", s, out)
				}
			}
			for _, s := range c.no {
				if strings.Contains(out, s) {
					t.Fatal("unexpected", s, out)
				}
			}
		})
	}
	for _, md := range []string{"⏳ — **pending**", "a — **b**", "`deducted = amount × count` → **ok**", "• outbox → `MoveBonusToCash` → **WAGERING_COMPLETE**", "⚠️ **NOT READY** — see §9", "── *italic* ──", "[→ link](https://example.com/a—b) — **after**", "≥ 5 ≈ `x` ≤ **y**"} {
		out, e := MarkdownToStorage(md)
		if e != nil || out == "" {
			t.Fatal(md, out, e)
		}
	}
}
