package channels

import (
	"strings"
	"testing"
	"unicode"
)

const sourceAnswer = "## Summary\nI fixed **two bugs** in `parse_args` — see [PR #12](https://github.com/o/r/pull/12).\n\n- the `max_rows` cap & retention\n* a <tag> in snake_case_name\n\n| File | Change |\n|------|--------|\n| **a.rs** | `fix` |\n| bb.rs | tests |\n\n```rust\nlet x = a < b && c;\n```"

func TestSourceGFMSlackTypicalAgentAnswer(t *testing.T) {
	want := strings.Join([]string{"*Summary*", "I fixed *two bugs* in `parse_args` — see <https://github.com/o/r/pull/12|PR #12>.", "", "• the `max_rows` cap & retention", "• a <tag> in snake_case_name", "", "```", "File  | Change", "------+-------", "a.rs  | fix", "bb.rs | tests", "```", "", "```", "let x = a < b && c;", "```"}, "\n")
	if got := ToSlackMrkdwn(sourceAnswer); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}
func TestSourceGFMTelegramEscapesAndBalances(t *testing.T) {
	out := ToTelegramHTML(sourceAnswer)
	if !strings.HasPrefix(out, "<b>Summary</b>\n") {
		t.Fatal(out)
	}
	for _, s := range []string{"I fixed <b>two bugs</b> in <code>parse_args</code>", `<a href="https://github.com/o/r/pull/12">PR #12</a>`, "• the <code>max_rows</code> cap &amp; retention", "• a &lt;tag&gt; in snake_case_name", "<pre>File  | Change\n", "<pre>let x = a &lt; b &amp;&amp; c;</pre>"} {
		if !strings.Contains(out, s) {
			t.Fatal(s, out)
		}
	}
	for _, tag := range []string{"b", "i", "s", "code", "pre", "a"} {
		if strings.Count(out, "<"+tag+">")+strings.Count(out, "<"+tag+" ") != strings.Count(out, "</"+tag+">") {
			t.Fatal(tag, out)
		}
	}
}
func TestSourceGFMEmphasisEdgeCasesStayLiteral(t *testing.T) {
	for _, v := range []struct{ in, want string }{{"2 * 3 * 4", "2 * 3 * 4"}, {"a **b", "a **b"}, {"call foo_bar_baz()", "call foo_bar_baz()"}, {"_it_ and ~~gone~~", "<i>it</i> and <s>gone</s>"}, {"`**x**`", "<code>**x**</code>"}} {
		if got := ToTelegramHTML(v.in); got != v.want {
			t.Fatal(v, got)
		}
	}
	for _, v := range []struct{ in, want string }{{"_it_ and ~~gone~~", "_it_ and ~gone~"}, {"*Done* <https://x|x>", "*Done* <https://x|x>"}, {"`**x**`", "`**x**`"}} {
		if got := ToSlackMrkdwn(v.in); got != v.want {
			t.Fatal(v, got)
		}
	}
}
func TestSourceGFMLinksWithParenthesesAndBareLabels(t *testing.T) {
	if got := ToSlackMrkdwn("[wiki](https://en.wikipedia.org/wiki/Rust_(language))"); got != "<https://en.wikipedia.org/wiki/Rust_(language)|wiki>" {
		t.Fatal(got)
	}
	if got := ToTelegramHTML("[a & b](https://x.test/?a=1&b=2)"); got != `<a href="https://x.test/?a=1&amp;b=2">a &amp; b</a>` {
		t.Fatal(got)
	}
	if got := ToSlackMrkdwn("[x] done"); got != "[x] done" {
		t.Fatal(got)
	}
}
func TestSourceGFMLineAndUnicodePropertyBoundaries(t *testing.T) {
	if unicode.Version != "17.0.0" {
		t.Fatal("source property table version must be reviewed", unicode.Version)
	}
	for _, v := range []struct{ in, want string }{{"a\r\nb\n", "a\nb"}, {"a\r", "a\r"}, {"\n", ""}, {"~~~go\nx < y\n", "```\nx < y\n```"}, {"\u0345_it_", "\u0345_it_"}, {"Ⅷ_it_", "Ⅷ_it_"}, {"²_it_", "²_it_"}} {
		if got := ToSlackMrkdwn(v.in); got != v.want {
			t.Fatal(v, got)
		}
	}
}
