package transcript

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSourceTextAndInputCaps(t *testing.T) {
	value := ParseLine(`{"a":1e300,"b":-5.0,"c":7.9,"d":18446744073709551615,"e":"9"}`)
	if U64Of(value, "a") != nil || U64Of(value, "b") != nil || U64Of(value, "e") != nil || U64Of(value, "c") == nil || *U64Of(value, "c") != 7 || *U64Of(value, "d") != ^uint64(0) {
		t.Fatal(value)
	}
	cut, truncated := CapText(strings.Repeat("é", ToolTextCap))
	if !truncated || !utf8.ValidString(cut) || !strings.HasSuffix(cut, "[truncated]") {
		t.Fatal(len(cut), truncated)
	}
	big := ClipInput(map[string]any{"x": strings.Repeat("<&>", ToolInputCap)}).(map[string]any)
	if big["_truncated"] != true || big["bytes"] != uint64(len(`{"x":"`)+3*ToolInputCap+len(`"}`)) {
		t.Fatal(big["bytes"])
	}
	if string(SourceJSON(map[string]any{"s": "<&>\u2028", "n": json.Number("1e0")})) != "{\"n\":1.0,\"s\":\"<&>\u2028\"}" {
		t.Fatal(string(SourceJSON(map[string]any{"s": "<&>\u2028", "n": json.Number("1e0")})))
	}
}
func TestSourcePseudoTagsAndPatchArtifacts(t *testing.T) {
	clean, notes := ExtractPseudoTags("hello\n<system-reminder>\nremember X\n</system-reminder>\nworld")
	if clean != "hello\n\nworld" || len(notes) != 1 || notes[0].Kind != NoteSystemReminder || notes[0].Body == nil || *notes[0].Body != "remember X" {
		t.Fatal(clean, notes)
	}
	clean, notes = ExtractPseudoTags("<command-name>/commit</command-name>\n<command-message>commit</command-message>\n<command-args>-m x</command-args>")
	if clean != "" || len(notes) != 2 || notes[0].Title != "/commit -m x" {
		t.Fatal(clean, notes)
	}
	patch := StructuredPatchToUnified(ParseLine(`[{"oldStart":1,"oldLines":1,"newStart":1,"newLines":2,"lines":["-a","+b","+c"]}]`), stringValue("x.rs"))
	if patch == nil || *patch != "--- a/x.rs\n+++ b/x.rs\n@@ -1,1 +1,2 @@\n-a\n+b\n+c\n" {
		t.Fatal(patch)
	}
	urls := PRURLs("Opened https://github.com/o/r/pull/12. Also (https://bitbucket.org/w/r/pull-requests/7) https://github.com/o/r/issues/3")
	if len(urls) != 2 || PRLabel(urls[0]) != "o/r#12" {
		t.Fatal(urls)
	}
	if FormatRFC3339Millis(-1) != "1969-12-31T23:59:59.999Z" || FormatRFC3339Millis(1709210096789) != "2024-02-29T12:34:56.789Z" {
		t.Fatal("millis")
	}
}
func TestImageStoreStableIDsAndConfinedLookup(t *testing.T) {
	store := NewImageStore(t.TempDir())
	id := store.Put("image/png", "aGVsbG8=")
	if id != ImageID("aGVsbG8=") {
		t.Fatal(id)
	}
	path, mime, ok := store.Find(id)
	if !ok || mime != "image/png" || !strings.HasSuffix(path, id+".png") {
		t.Fatal(path, mime, ok)
	}
	if _, _, ok := store.Find("../escape"); ok {
		t.Fatal("escaped")
	}
	bad := store.Put("image/png", "not valid base64")
	if _, _, ok := store.Find(bad); ok {
		t.Fatal("bad data persisted")
	}
}
