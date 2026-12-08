package textutil

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func equal(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}
func object(t *testing.T, text string) map[string]any {
	t.Helper()
	value, ok := ExtractJSON(text)
	if !ok {
		t.Fatalf("no JSON extracted from %q", text)
	}
	m, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("expected object, got %#v", value)
	}
	return m
}

func TestClipBytesCutsOnACharBoundaryAndMarksTheCut(t *testing.T) {
	for _, c := range []struct {
		s    string
		max  int
		want string
	}{{"hello", 5, "hello"}, {"hello", 3, "hel…"}, {"héllo", 2, "h…"}, {"", 0, ""}} {
		equal(t, ClipBytes(c.s, c.max), c.want)
	}
}
func TestExtractJSONPrefersAFenceOverAnEarlierBareBrace(t *testing.T) {
	equal(t, object(t, "Use {x} here.\n```json\n{\"a\": 1}\n```")["a"], json.Number("1"))
	v, ok := ExtractJSON("```json\n[1, 2]\n```")
	equal(t, ok, true)
	equal(t, v.([]any)[1], json.Number("2"))
	// An earlier valid object must also lose to the fence.
	equal(t, object(t, "{\"a\":0} ```json {\"a\":1} ``` ")["a"], json.Number("1"))
}
func TestExtractJSONSkipsSpansThatDoNotParse(t *testing.T) {
	s := "Fill in {placeholder} then: {\"ok\": true} trailing }"
	equal(t, object(t, s)["ok"], true)
	v, ok := FindJSONObject(s)
	equal(t, ok, true)
	equal(t, v, "{placeholder}")
}
func TestExtractJSONRespectsBracesAndEscapesInsideStrings(t *testing.T) {
	v := object(t, `note: {"msg": "a } brace and \" quote {", "n": {"b": 2}} done`)
	equal(t, v["msg"], "a } brace and \" quote {")
	equal(t, v["n"].(map[string]any)["b"], json.Number("2"))
}
func TestExtractJSONIgnoresQuotesInProseBeforeTheObject(t *testing.T) {
	equal(t, object(t, "The agent said \"done and here's the result: {\"a\": 1}")["a"], json.Number("1"))
}
func TestExtractJSONNoneForProseOrUnclosedObjects(t *testing.T) {
	for _, s := range []string{"", "no json here", "{\"a\": 1"} {
		_, ok := ExtractJSON(s)
		equal(t, ok, false)
	}
	_, ok := FindJSONObject("{ never closed")
	equal(t, ok, false)
	equal(t, object(t, "```json\n{bad}\n``` {\"a\":3}")["a"], json.Number("3"))
}
func TestExtractJSONSkipsAnUnbalancedBraceInProse(t *testing.T) {
	equal(t, object(t, "Changed the `if x {` guard. {\"approved\":true,\"findings\":[]}")["approved"], true)
	s := "drafted from the `fn x() {}` change: {\"title\":\"t\"}"
	v, ok := ExtractJSONWhere(s, func(v any) bool { m, ok := v.(map[string]any); return ok && m["title"] != nil })
	equal(t, ok, true)
	equal(t, v.(map[string]any)["title"], "t")
	span, ok := FindJSONObject("a { b { \"c\": 1 }")
	equal(t, ok, true)
	equal(t, span, "{ \"c\": 1 }")
	equal(t, len(balancedObjectSpans(s)), 2)
}
func TestClipCharsCountsCharsNotBytes(t *testing.T) {
	for _, c := range []struct {
		s    string
		max  int
		want string
	}{{"héllo", 5, "héllo"}, {"héllo", 2, "hé…"}, {"日本語テキスト", 3, "日本語…"}, {"", 0, ""}, {"ab", 0, "…"}} {
		equal(t, ClipChars(c.s, c.max), c.want)
	}
}
func TestClipCharsWithUsesTheMarkerOnlyWhenCut(t *testing.T) {
	equal(t, ClipCharsWith("abcdef", 3, "\n…[truncated]"), "abc\n…[truncated]")
	equal(t, ClipCharsWith("abc", 3, "!"), "abc")
}
func TestPrefixCharsBorrowsWithoutAMarker(t *testing.T) {
	equal(t, PrefixChars("🦀🦀🦀", 2), "🦀🦀")
	equal(t, PrefixChars("ab", 5), "ab")
}
func TestClipBytesNeverSplitsAChar(t *testing.T) {
	for _, c := range []struct {
		s    string
		max  int
		want string
	}{{"aé", 2, "a"}, {"aé", 3, "aé"}, {"🦀x", 3, ""}, {"abc", 10, "abc"}} {
		equal(t, ClipBytesOnCharBoundary(c.s, c.max), c.want)
	}
}
func TestStripANSIRemovesCSIOSCAndTwoCharEscapesOnly(t *testing.T) {
	for _, c := range []struct{ s, want string }{{"\x1b[31mred\x1b[0m", "red"}, {"\x1b[?25lhide", "hide"}, {"\x1b]0;title\x07body", "body"}, {"\x1b]8;;http://x\x1b\\link", "link"}, {"a\x1b=b", "ab"}, {"l1\r\nl2\tx", "l1\r\nl2\tx"}, {"trailing\x1b", "trailing"}} {
		equal(t, StripANSI(c.s), c.want)
	}
	equal(t, StripANSIBytes([]byte("ok\xff\x1b[1m!")), "ok\ufffd!")
}
func TestUTF8BudgetBoundaries(t *testing.T) {
	s := "aé日🦀z"
	for max := 0; max <= len(s)+1; max++ {
		got := ClipBytesOnCharBoundary(s, max)
		if !utf8.ValidString(got) || len(got) > max {
			t.Fatalf("invalid prefix at budget %d: %q", max, got)
		}
		if len(got) < len(s) {
			_, size := utf8.DecodeRuneInString(s[len(got):])
			if len(got)+size <= max {
				t.Fatalf("prefix not maximal at %d", max)
			}
		}
	}
	equal(t, ClipChars("e\u0301x", 1), "e…") // Unicode scalar values, not graphemes.
	equal(t, ClipBytes("🦀", 0), "…")
	equal(t, Ellipsis, "…")
}
func TestANSIIncompleteSequencesAndControls(t *testing.T) {
	for _, c := range []struct{ s, want string }{{"a\x1b[31", "a"}, {"a\x1b]title", "a"}, {"a\x1b]title\x1bXb", "aXb"}, {"\x1béx", "x"}, {"a\x00\x07\x08b", "a\x00\x07\x08b"}, {"a\x1b[日mb", "ab"}} {
		equal(t, StripANSI(c.s), c.want)
	}
	for _, c := range []struct {
		raw  []byte
		want string
	}{{[]byte{0xff, 0xff}, "��"}, {[]byte{0xe2, 0x82}, "�"}, {[]byte{0xe2, 0x82, 'a'}, "�a"}, {[]byte{0xe0, 0x80, 0x80}, "���"}, {[]byte{0xf0, 0x9f, 0xa6, 0x80}, "🦀"}} {
		equal(t, StripANSIBytes(c.raw), c.want)
	}
}
func TestJSONFenceFallbackAndPredicateOrder(t *testing.T) {
	for _, c := range []struct {
		s    string
		want any
	}{{"```json true ```", true}, {"```json null ```", nil}, {"```json 9007199254740993 ```", json.Number("9007199254740993")}, {"```json {bad} ``` ```json [1] ```", nil}, {"```json {\"a\":1} trailing ``` {\"a\":2}", map[string]any{"a": json.Number("1")}}} {
		v, ok := ExtractJSON(c.s)
		if c.s == "```json {bad} ``` ```json [1] ```" {
			equal(t, ok, false)
		} else {
			equal(t, ok, true)
			equal(t, v, c.want)
		}
	}
	var seen []any
	v, ok := ExtractJSONWhere("{} ```json [1] ``` {\"a\":2}", func(v any) bool { seen = append(seen, v); m, ok := v.(map[string]any); return ok && m["a"] != nil })
	equal(t, ok, true)
	equal(t, v, map[string]any{"a": json.Number("2")})
	equal(t, len(seen), 3)
	_, ok = ExtractJSONWhere("{} {}", func(any) bool { return false })
	equal(t, ok, false)
	equal(t, object(t, "```json {\"a\":1}")["a"], json.Number("1"))
	equal(t, object(t, `{ "broken": " } {"ok":true}`)["ok"], true)
}

func TestJSONRejectsValuesSerdeJSONRejects(t *testing.T) {
	for _, body := range []string{`"\uD800"`, `"\uDC00"`, `"\uD800x"`, `1e999`, `-1e999`, strings.Repeat("[", 128) + strings.Repeat("]", 128)} {
		_, ok := ExtractJSON("```json " + body + " ```")
		if ok {
			t.Fatalf("accepted invalid JSON body %q", body)
		}
	}
	v, ok := ExtractJSON(`` + "```json " + `"\uD83E\uDD80"` + " ```")
	equal(t, ok, true)
	equal(t, v, "🦀")
	_, ok = ExtractJSON("```json " + strings.Repeat("[", 127) + strings.Repeat("]", 127) + " ```")
	equal(t, ok, true)
}

func TestJSONRejectsOverflowBeforeDuplicateKeyOverwritesIt(t *testing.T) {
	_, ok := ExtractJSON("```json " + `{"n":1e999,"n":1}` + " ```")
	equal(t, ok, false)
}
