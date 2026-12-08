package issues

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

type j = map[string]any

func at(s string) j                { return j{"type": "text", "text": s} }
func am(kind string) j             { return j{"type": kind} }
func al(href string) j             { return j{"type": "link", "attrs": j{"href": href}} }
func atm(s string, marks ...any) j { return j{"type": "text", "text": s, "marks": marks} }
func ap(kids ...any) j {
	v := j{"type": "paragraph"}
	if len(kids) > 0 {
		v["content"] = kids
	}
	return v
}
func an(kind string, kids ...any) j { return j{"type": kind, "content": kids} }
func ah(level int, s string) j {
	return j{"type": "heading", "attrs": j{"level": level}, "content": []any{at(s)}}
}
func acode(lang, text string) j {
	v := j{"type": "codeBlock"}
	if lang != "" {
		v["attrs"] = j{"language": lang}
	}
	if text != "" {
		v["content"] = []any{at(text)}
	}
	return v
}
func adoc(kids ...any) j {
	if kids == nil {
		kids = []any{}
	}
	return j{"type": "doc", "version": 1, "content": kids}
}
func atable(rows ...[][]any) j {
	out := []any{}
	for i, row := range rows {
		kind := "tableCell"
		if i == 0 {
			kind = "tableHeader"
		}
		cells := []any{}
		for _, cell := range row {
			cells = append(cells, j{"type": kind, "attrs": j{}, "content": []any{ap(cell...)}})
		}
		out = append(out, an("tableRow", cells...))
	}
	return j{"type": "table", "attrs": j{"isNumberColumnEnabled": false, "layout": "default"}, "content": out}
}
func adfGolden(t *testing.T, md string, want any) ADFDocument {
	t.Helper()
	got, e := MarkdownToADF(md)
	if e != nil {
		t.Fatal(e)
	}
	if e = ValidateADF(got); e != nil {
		t.Fatal("invalid emitter", e)
	}
	var parsed any
	d := json.NewDecoder(bytes.NewReader(adfRaw(got)))
	d.UseNumber()
	if e = d.Decode(&parsed); e != nil {
		t.Fatal(e)
	}
	a, _ := json.Marshal(parsed)
	b, _ := json.Marshal(want)
	if !bytes.Equal(a, b) {
		t.Fatalf("Markdown%q\ngot%s\nwant%s", md, a, b)
	}
	return got
}
func TestSourceADFEmptyInputIsEmptyDoc(t *testing.T) {
	adfGolden(t, "", adoc())
	adfGolden(t, "\n  \n", adoc())
}
func TestSourceADFHeadingsH1ToH6ATXAndSetext(t *testing.T) {
	adfGolden(t, "# One\n## Two ##\n### Three\n#### Four\n##### Five\n###### Six\n####### seven\n\nSet1\n===\n\nSet2\n---", adoc(ah(1, "One"), ah(2, "Two"), ah(3, "Three"), ah(4, "Four"), ah(5, "Five"), ah(6, "Six"), ap(at("####### seven")), ah(1, "Set1"), ah(2, "Set2")))
}
func TestSourceADFParagraphsAndHardBreaks(t *testing.T) {
	adfGolden(t, "line one\nline two  \nline three\\\nfour<br>five\n\nnext para", adoc(ap(at("line one"), am("hardBreak"), at("line two"), am("hardBreak"), at("line three"), am("hardBreak"), at("four"), am("hardBreak"), at("five")), ap(at("next para"))))
}
func TestSourceADFInlineMarksNestAndCodeKeepsOnlyLink(t *testing.T) {
	adfGolden(t, "**bold** *it* _it2_ __b2__ ~~gone~~ `x*y` ***both*** **bold *and it***", adoc(ap(atm("bold", am("strong")), at(" "), atm("it", am("em")), at(" "), atm("it2", am("em")), at(" "), atm("b2", am("strong")), at(" "), atm("gone", am("strike")), at(" "), atm("x*y", am("code")), at(" "), atm("both", am("strong"), am("em")), at(" "), atm("bold ", am("strong")), atm("and it", am("strong"), am("em")))))
	adfGolden(t, "**see `cfg`**", adoc(ap(atm("see ", am("strong")), atm("cfg", am("code")))))
}
func TestSourceADFLiteralPunctuationStaysText(t *testing.T) {
	adfGolden(t, "snake_case_name 2 * 3 * 4 \\*not em\\* a ~ b [1] ``", adoc(ap(at("snake_case_name 2 * 3 * 4 *not em* a ~ b [1] ``"))))
}
func TestSourceADFLinksAutolinksBareURLsAndImages(t *testing.T) {
	adfGolden(t, "[docs](https://x.io/a \"title\") <https://y.io> see https://z.io/p(1). ![shot](https://i.io/s.png) [**b**](https://b.io)", adoc(ap(atm("docs", al("https://x.io/a")), at(" "), atm("https://y.io", al("https://y.io")), at(" see "), atm("https://z.io/p(1)", al("https://z.io/p(1)")), at(". "), atm("shot", al("https://i.io/s.png")), at(" "), atm("b", am("strong"), al("https://b.io")))))
	adfGolden(t, "[`run`](https://r.io)", adoc(ap(atm("run", am("code"), al("https://r.io")))))
}
func TestSourceADFBulletOrderedAndNestedLists(t *testing.T) {
	ordered := an("orderedList", an("listItem", ap(at("three"))), an("listItem", ap(at("four"), am("hardBreak"), at("continued")), ap(at("second para"))))
	ordered["attrs"] = j{"order": 3}
	adfGolden(t, "- a\n- b **bold**\n  - b1\n    1. deep\n  - b2\n- c\n\n3. three\n4. four\n   continued\n\n   second para", adoc(an("bulletList", an("listItem", ap(at("a"))), an("listItem", ap(at("b "), atm("bold", am("strong"))), an("bulletList", an("listItem", ap(at("b1")), an("orderedList", an("listItem", ap(at("deep"))))), an("listItem", ap(at("b2"))))), an("listItem", ap(at("c")))), ordered))
}
func TestSourceADFLooseListWithBlankLinesStaysOneList(t *testing.T) {
	adfGolden(t, "1. one\n\n2. two\n\n* x\n+ y", adoc(an("orderedList", an("listItem", ap(at("one"))), an("listItem", ap(at("two")))), an("bulletList", an("listItem", ap(at("x"))), an("listItem", ap(at("y"))))))
}
func TestSourceADFTaskListsTopLevelNestedAndDegraded(t *testing.T) {
	nested := j{"type": "taskList", "attrs": j{"localId": "otto-tasks-3"}, "content": []any{j{"type": "taskItem", "attrs": j{"localId": "otto-task-4", "state": "TODO"}, "content": []any{at("sub")}}}}
	adfGolden(t, "- [ ] todo **now**\n- [x] done\n  - [ ] sub", adoc(j{"type": "taskList", "attrs": j{"localId": "otto-tasks-1"}, "content": []any{j{"type": "taskItem", "attrs": j{"localId": "otto-task-2", "state": "TODO"}, "content": []any{at("todo "), atm("now", am("strong"))}}, j{"type": "taskItem", "attrs": j{"localId": "otto-task-5", "state": "DONE"}, "content": []any{at("done")}}, nested}}))
	adfGolden(t, "- [x] shipped\n- plain", adoc(an("bulletList", an("listItem", ap(at("☑ "), at("shipped"))), an("listItem", ap(at("plain"))))))
}
func TestSourceADFBlockquotesAndCalloutPanels(t *testing.T) {
	adfGolden(t, "> quoted *text*\n> - item\n>\n> # not a heading here", adoc(an("blockquote", ap(at("quoted "), atm("text", am("em"))), an("bulletList", an("listItem", ap(at("item")))), ap(atm("not a heading here", am("strong"))))))
	for _, c := range []struct{ marker, panel string }{{"NOTE", "info"}, {"INFO", "info"}, {"IMPORTANT", "note"}, {"TIP", "success"}, {"WARNING", "warning"}, {"CAUTION", "error"}} {
		adfGolden(t, fmt.Sprintf("> [!%s]\n> Be **careful**\n> ## Sub", c.marker), adoc(j{"type": "panel", "attrs": j{"panelType": c.panel}, "content": []any{ap(at("Be "), atm("careful", am("strong"))), ah(2, "Sub")}}))
	}
	adfGolden(t, "> [!WARNING] Heads up\n> ```\n> a\n> b\n> ```", adoc(j{"type": "panel", "attrs": j{"panelType": "warning"}, "content": []any{ap(at("Heads up")), ap(atm("a", am("code")), am("hardBreak"), atm("b", am("code")))}}))
}
func TestSourceADFFencedCodeWithLanguageAndRules(t *testing.T) {
	adfGolden(t, "```rust\nfn main() {\n    println!(\"*not em*\");\n}\n```\n---\n~~~\nplain\n~~~\n```\n```\n***", adoc(acode("rust", "fn main() {\n    println!(\"*not em*\");\n}"), am("rule"), acode("", "plain"), acode("", ""), am("rule")))
	adfGolden(t, "```sh\necho hi", adoc(acode("sh", "echo hi")))
	adfGolden(t, "- step\n  ```bash\n  make\n  ```", adoc(an("bulletList", an("listItem", ap(at("step")), acode("bash", "make")))))
}
func TestSourceADFSimpleTableHasHeaderRow(t *testing.T) {
	adfGolden(t, "| Name | Value |\n|------|-------|\n| a | 1 |\n| b | 2 |", adoc(atable([][]any{{at("Name")}, {at("Value")}}, [][]any{{at("a")}, {at("1")}}, [][]any{{at("b")}, {at("2")}})))
}
func TestSourceADFComplexTables(t *testing.T) {
	md := "Intro line\n| **Key** | Desc | Link |\n|:--|:-:|--:|\n| `a\\|b` and `c` | *em* ~~old~~ new | [site](https://s.io) |\n|  | only \\| pipe |\n| x | y | z | extra |\nafter <br> table"
	adfGolden(t, md, adoc(ap(at("Intro line")), atable([][]any{{atm("Key", am("strong"))}, {at("Desc")}, {at("Link")}, {}}, [][]any{{atm("a|b", am("code")), at(" and "), atm("c", am("code"))}, {atm("em", am("em")), at(" "), atm("old", am("strike")), at(" new")}, {atm("site", al("https://s.io"))}, {}}, [][]any{{}, {at("only | pipe")}, {}, {}}, [][]any{{at("x")}, {at("y")}, {at("z")}, {at("extra")}}), ap(at("after "), am("hardBreak"), at(" table"))))
}
func TestSourceADFTablesWithoutOuterPipesAndBR(t *testing.T) {
	adfGolden(t, "a | b\n--- | ---\nline1<br>line2 | 2", adoc(atable([][]any{{at("a")}, {at("b")}}, [][]any{{at("line1"), am("hardBreak"), at("line2")}, {at("2")}})))
}
func TestSourceADFTablesNestedWhereForbiddenDegradeToRows(t *testing.T) {
	adfGolden(t, "- item\n\n  | h1 | h2 |\n  |----|----|\n  | 1 | 2 |", adoc(an("bulletList", an("listItem", ap(at("item")), ap(atm("h1 | h2", am("strong"))), ap(at("1 | 2"))))))
}
func TestSourceADFEmojiAndMentionsPassThrough(t *testing.T) {
	adfGolden(t, "Ship it 🚀 :tada: @alice — done ✅", adoc(ap(at("Ship it 🚀 :tada: @alice — done ✅"))))
}
func TestSourceADFRealisticIssueDescriptionValidator(t *testing.T) {
	md := "## Problem\nLogin fails for **SSO** users after `v2.3`.\n\n### Steps\n1. Open https://app.example.com\n2. Click *Sign in*\n   - with SSO\n   - [ ] not with password\n\n> [!WARNING]\n> Affects prod.\n\n| Env | Status | Notes |\n|-----|--------|-------|\n| prod | ❌ | see [log](https://log.io/1) |\n| stg | ✅ | |\n\n```json\n{\"error\": \"invalid_grant\"}\n```\n---\n- [ ] fix\n- [x] triage"
	doc, e := MarkdownToADF(md)
	if e != nil {
		t.Fatal(e)
	}
	if e = ValidateADF(doc); e != nil {
		t.Fatal(e)
	}
	var parsed j
	if e = json.Unmarshal(adfRaw(doc), &parsed); e != nil {
		t.Fatal(e)
	}
	kinds := []string{}
	for _, v := range parsed["content"].([]any) {
		kinds = append(kinds, v.(map[string]any)["type"].(string))
	}
	want := []string{"heading", "paragraph", "heading", "orderedList", "panel", "table", "codeBlock", "rule", "taskList"}
	if strings.Join(kinds, ",") != strings.Join(want, ",") {
		t.Fatal(kinds)
	}
	found := ""
	for _, s := range ADFOutline(doc) {
		if strings.HasPrefix(s, "table") {
			found = s
			break
		}
	}
	if found != "table[3x3,header]" {
		t.Fatal(found)
	}
}
func TestSourceADFPathologicalInlineInputStaysFast(t *testing.T) {
	start := time.Now()
	for _, md := range []string{strings.Repeat("*a ", 2000), strings.Repeat("**a *b ", 1000), strings.Repeat("_x ~~y [z ", 1000), strings.Repeat("*", 3000) + "a", strings.Repeat("*a ", 5000) + strings.Repeat(" a*", 5000), strings.Repeat("[", 3000) + "deep"} {
		doc, e := MarkdownToADF(md)
		if e != nil {
			t.Fatal(e)
		}
		if e = ValidateADF(doc); e != nil {
			t.Fatal(e)
		}
		var v j
		_ = json.Unmarshal(adfRaw(doc), &v)
		if v["content"].([]any)[0].(map[string]any)["type"] != "paragraph" {
			t.Fatal(string(adfRaw(doc)))
		}
	}
	for _, c := range []struct{ md, kind string }{{strings.Repeat("> ", 5000) + "bottom", "blockquote"}, {func() string {
		var b strings.Builder
		for n := 0; n < 3000; n++ {
			fmt.Fprintf(&b, "%s- l%d\n", strings.Repeat("  ", n), n)
		}
		return b.String()
	}(), "bulletList"}} {
		doc, e := MarkdownToADF(c.md)
		if e != nil {
			t.Fatal(e)
		}
		if e = ValidateADF(doc); e != nil {
			t.Fatal(e)
		}
		var v j
		_ = json.Unmarshal(adfRaw(doc), &v)
		if v["content"].([]any)[0].(map[string]any)["type"] != c.kind {
			t.Fatal(string(adfRaw(doc)))
		}
	}
	if time.Since(start) >= 10*time.Second {
		t.Fatal("source10second bound exceeded")
	}
}
