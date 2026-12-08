package issues

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func storageCode(lang, body string) string {
	param := ""
	if lang != "" {
		param = `<ac:parameter ac:name="language">` + lang + `</ac:parameter>`
	}
	return `<ac:structured-macro ac:name="code">` + param + `<ac:plain-text-body><![CDATA[` + body + `]]></ac:plain-text-body></ac:structured-macro>`
}
func storageGolden(t *testing.T, md, want string) string {
	t.Helper()
	got, e := MarkdownToStorage(md)
	if e != nil {
		t.Fatal(e)
	}
	if got != want {
		t.Fatalf("Markdown %q\ngot %s\nwant%s", md, got, want)
	}
	if e := ValidateStorage(got); e != nil {
		t.Fatal("emitter invalid", e)
	}
	return got
}
func TestSourceStorageEmptyInputIsAnEmptyBody(t *testing.T) {
	storageGolden(t, "", "")
	storageGolden(t, "\n \n", "")
}
func TestSourceStorageHeadingsParagraphsAndHardBreaks(t *testing.T) {
	storageGolden(t, "# One\n###### Six\n\nSet\n---\n\nline one\nline two  \nthree\\\nfour<br>five", "<h1>One</h1><h6>Six</h6><h2>Set</h2><p>line one<br />line two<br />three<br />four<br />five</p>")
}
func TestSourceStorageInlineMarksLinksAndEscaping(t *testing.T) {
	storageGolden(t, "**b** *i* ~~s~~ `c` [l](https://l.io) ***both*** a & b < c > d \"q\"", `<p><strong>b</strong> <em>i</em> <s>s</s> <code>c</code> <a href="https://l.io">l</a> <strong><em>both</em></strong> a &amp; b &lt; c &gt; d "q"</p>`)
	storageGolden(t, "[**b**](https://b.io) [`run`](https://r.io?a=1&b=\"2\") **see `cfg`**", `<p><a href="https://b.io"><strong>b</strong></a> <a href="https://r.io?a=1&amp;b=&quot;2&quot;"><code>run</code></a> <strong>see </strong><code>cfg</code></p>`)
	storageGolden(t, "![shot](https://i.io/s.png) <https://y.io>", `<p><a href="https://i.io/s.png">shot</a> <a href="https://y.io">https://y.io</a></p>`)
}
func TestSourceStorageNestedOrderedAndLooseListsKeepTextInlineInLI(t *testing.T) {
	storageGolden(t, "- a\n- b **bold**\n  - b1\n    1. deep\n- c", `<ul><li>a</li><li>b <strong>bold</strong><ul><li>b1<ol><li>deep</li></ol></li></ul></li><li>c</li></ul>`)
	storageGolden(t, "3. three\n4. four\n   continued\n\n   second para", `<ol start="3"><li>three</li><li>four<br />continued<p>second para</p></li></ol>`)
}
func TestSourceStorageTaskListsAreNativeAndNest(t *testing.T) {
	storageGolden(t, "- [ ] todo **now**\n- [x] done\n  - [ ] sub", `<ac:task-list><ac:task><ac:task-id>1</ac:task-id><ac:task-status>incomplete</ac:task-status><ac:task-body>todo <strong>now</strong></ac:task-body></ac:task><ac:task><ac:task-id>2</ac:task-id><ac:task-status>complete</ac:task-status><ac:task-body>done<ac:task-list><ac:task><ac:task-id>3</ac:task-id><ac:task-status>incomplete</ac:task-status><ac:task-body>sub</ac:task-body></ac:task></ac:task-list></ac:task-body></ac:task></ac:task-list>`)
	storageGolden(t, "- [x] shipped\n- plain", `<ul><li>☑ shipped</li><li>plain</li></ul>`)
}
func TestSourceStorageBlockquotesAndCalloutPanels(t *testing.T) {
	storageGolden(t, "> quoted *text*\n> # heading\n> - item", `<blockquote><p>quoted <em>text</em></p><h1>heading</h1><ul><li>item</li></ul></blockquote>`)
	for _, c := range []struct{ marker, macro string }{{"NOTE", "info"}, {"INFO", "info"}, {"TIP", "tip"}, {"IMPORTANT", "note"}, {"WARNING", "warning"}, {"CAUTION", "warning"}} {
		storageGolden(t, fmt.Sprintf("> [!%s] Heads up\n> Be **careful**\n> ```sh\n> rm -rf x\n> ```", c.marker), `<ac:structured-macro ac:name="`+c.macro+`"><ac:rich-text-body><p>Heads up<br />Be <strong>careful</strong></p>`+storageCode("sh", "rm -rf x")+`</ac:rich-text-body></ac:structured-macro>`)
	}
}
func TestSourceStorageCodeMacrosWithLanguageAndCDATATerminators(t *testing.T) {
	storageGolden(t, "```Rust\nfn main() {}\n```", storageCode("rust", "fn main() {}"))
	storageGolden(t, "```\n```", storageCode("", ""))
	storageGolden(t, "```html\n<p>&amp; \"x\"</p>\n```", storageCode("html", `<p>&amp; "x"</p>`))
	out := storageGolden(t, "```js\nconst a = b[c[0]]>1;\nx]]>]]>y\n```", storageCode("js", "const a = b[c[0]]]]><![CDATA[>1;\nx]]]]><![CDATA[>]]]]><![CDATA[>y"))
	if got := StoragePlainText(out); got != "const a = b[c[0]]>1; x]]>]]>y" {
		t.Fatal(got)
	}
	if got := StorageOutline(out); !reflect.DeepEqual(got, []string{"code:js"}) {
		t.Fatal(got)
	}
}
func TestSourceStorageRules(t *testing.T) {
	storageGolden(t, "a\n\n---\n\n***\nb", "<p>a</p><hr /><hr /><p>b</p>")
}
func TestSourceStorageSimpleTableHasTHHeader(t *testing.T) {
	storageGolden(t, "| A | B |\n|---|---|\n| 1 | 2 |", `<table><tbody><tr><th><p>A</p></th><th><p>B</p></th></tr><tr><td><p>1</p></td><td><p>2</p></td></tr></tbody></table>`)
}
func TestSourceStorageComplexTables(t *testing.T) {
	md := "| **Key** | Desc | Link |\n|:--|:-:|--:|\n| `a\\|b` and `c` | *em* ~~old~~ new | [site](https://s.io?x=1&y=2) |\n|  | only \\| pipe & <x> |\n| x | y | z | extra |\n| line1<br>line2 | 🚀 |"
	cell := func(tag, c string) string {
		if c == "" {
			return "<" + tag + "><p /></" + tag + ">"
		}
		return "<" + tag + "><p>" + c + "</p></" + tag + ">"
	}
	rows := [][]string{{"<strong>Key</strong>", "Desc", "Link", ""}, {"<code>a|b</code> and <code>c</code>", "<em>em</em> <s>old</s> new", `<a href="https://s.io?x=1&amp;y=2">site</a>`, ""}, {"", "only | pipe &amp; &lt;x&gt;", "", ""}, {"x", "y", "z", "extra"}, {"line1<br />line2", "🚀", "", ""}}
	var want strings.Builder
	want.WriteString("<table><tbody>")
	for i, row := range rows {
		tag := "td"
		if i == 0 {
			tag = "th"
		}
		want.WriteString("<tr>")
		for _, c := range row {
			want.WriteString(cell(tag, c))
		}
		want.WriteString("</tr>")
	}
	want.WriteString("</tbody></table>")
	out := storageGolden(t, md, want.String())
	if got := StorageOutline(out); !reflect.DeepEqual(got, []string{"table[5x4,header]"}) {
		t.Fatal(got)
	}
}
func TestSourceStorageTablesNestInsideListsAndQuotes(t *testing.T) {
	storageGolden(t, "- item\n\n  | h |\n  |---|\n  | v |", `<ul><li>item<table><tbody><tr><th><p>h</p></th></tr><tr><td><p>v</p></td></tr></tbody></table></li></ul>`)
}
func TestSourceStorageControlCharactersAndEmoji(t *testing.T) {
	storageGolden(t, "red \x1b[31mtext\x00 🚀 :tada: @alice", "<p>red [31mtext 🚀 :tada: @alice</p>")
}
func TestSourceStorageRealisticTestCaseOutline(t *testing.T) {
	md := "## TC-1 Login\nPrecondition: **SSO** user.\n\n### Steps\n1. Open https://app.example.com\n2. Click *Sign in*\n   - with SSO\n\n> [!WARNING]\n> NOT READY\n\n| Env | Status | Notes |\n|-----|--------|-------|\n| prod | ❌ | see [log](https://log.io/1) |\n| stg | ✅ | |\n\n```json\n{\"error\": \"invalid_grant\"}\n```\n---\n- [ ] fix\n- [x] triage"
	out, e := MarkdownToStorage(md)
	if e != nil {
		t.Fatal(e)
	}
	if e = ValidateStorage(out); e != nil {
		t.Fatal(e)
	}
	want := []string{"heading:2", "heading:3", "orderedList[2]", "bulletList[1]", "panel:warning", "table[3x3,header]", "code:json", "rule", "taskList[2]"}
	if got := StorageOutline(out); !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
}
func TestSourceStoragePathologicalInputStaysFastAndValid(t *testing.T) {
	start := time.Now()
	for _, md := range []string{strings.Repeat("*a ", 2000), strings.Repeat("> ", 3000) + "bottom", "| a |\n|---|\n" + strings.Repeat("| x |\n", 3000)} {
		out, e := MarkdownToStorage(md)
		if e != nil {
			t.Fatal(e)
		}
		if e = ValidateStorage(out); e != nil {
			t.Fatal(e)
		}
	}
	if time.Since(start) >= 10*time.Second {
		t.Fatal("source10second bound exceeded")
	}
}
