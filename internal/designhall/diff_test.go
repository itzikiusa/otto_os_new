package designhall

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestDiffJSONMatchesObjectsByIDAndBounded(t *testing.T) {
	s := SummarizeDiff(EncodingJSON, []byte(`{"objects":[{"id":"a","x":1},{"id":"b","x":2}],"bg":"#fff"}`), []byte(`{"objects":[{"id":"b","x":2},{"id":"a","x":5},{"id":"c"}],"bg":"#fff"}`))
	var out struct {
		Paths []string `json:"changed_paths"`
		Total int      `json:"changed_total"`
	}
	if e := json.Unmarshal(s, &out); e != nil {
		t.Fatal(e)
	}
	if !inStrings("objects[a].x", out.Paths) || !inStrings("+objects[c]", out.Paths) {
		t.Fatal(out)
	}
	for _, p := range out.Paths {
		if strings.Contains(p, "[b]") {
			t.Fatal(out)
		}
	}
	a, b := []int{}, []int{}
	for i := 0; i < 50; i++ {
		a = append(a, i)
		b = append(b, 100+i)
	}
	old, _ := json.Marshal(map[string]any{"k": a})
	next, _ := json.Marshal(map[string]any{"k": b})
	s = SummarizeDiff(EncodingJSON, old, next)
	if e := json.Unmarshal(s, &out); e != nil {
		t.Fatal(e)
	}
	if len(out.Paths) != 20 || out.Total != 50 {
		t.Fatal(out)
	}
}
func TestDiffTextAndBinaryCarryNoContent(t *testing.T) {
	s := SummarizeDiff(EncodingText, []byte("a\nb\nc\n"), []byte("a\nc\nd\ne\n"))
	if !strings.Contains(string(s), `"lines_added":2`) || !strings.Contains(string(s), `"lines_removed":1`) || strings.Contains(string(s), `"d"`) {
		t.Fatal(string(s))
	}
	s = SummarizeDiff(EncodingBinary, []byte("xx"), []byte("yyy"))
	if !strings.Contains(string(s), `"new_bytes":3`) {
		t.Fatal(string(s))
	}
	s = SummarizeDiff(EncodingJSON, []byte("{"), []byte("{}"))
	if !strings.Contains(string(s), `"unparsed":true`) {
		t.Fatal(string(s))
	}
}
func TestServicePureHelpersBoundAndClean(t *testing.T) {
	if _, e := CleanTitle("  "); e == nil {
		t.Fatal("empty")
	}
	s, e := CleanTitle(strings.Repeat("x", 400))
	if e != nil || len(s) != 300 {
		t.Fatal(s, e)
	}
	eq(t, CleanTags([]string{" Hero ", "hero", "", "cta"}), []string{"Hero", "cta"})
	if _, e = BoundJSON([]byte(`[1]`), 100, "x"); e == nil {
		t.Fatal("array")
	}
	if _, e = BoundJSON([]byte(`{"k":"`+strings.Repeat("y", 200)+`"}`), 100, "x"); e == nil {
		t.Fatal("cap")
	}
	deep := `{"a":{"b":{"c":{"d":{"e":{"f":{"g":{"h":{"i":1}}}}}}}}}`
	if _, e = BoundJSON([]byte(deep), 10000, "x"); e == nil {
		t.Fatal("depth")
	}
	for _, kind := range []string{"restored", "reference_added", "forked"} {
		if !inStrings(kind, SignalKinds()) {
			t.Fatal("source signal catalogue", kind)
		}
		if CheckSignalPayload(kind, []byte(`{}`)) == nil || CheckSignalPayload(kind, []byte(`{"from_version_id":" "}`)) == nil {
			t.Fatal(kind)
		}
	}
	for _, c := range [][2]string{{"restored", "from_version_id"}, {"reference_added", "target_artifact_id"}, {"forked", "source_artifact_id"}} {
		if e = CheckSignalPayload(c[0], []byte(fmt.Sprintf(`{"%s":"A"}`, c[1]))); e != nil {
			t.Fatal(e)
		}
	}
	if e = CheckSignalPayload("variant_chosen", []byte(`{}`)); e != nil {
		t.Fatal(e)
	}
	raw, e := BoundJSON([]byte(`null`), 10, "x")
	if e != nil || string(raw) != "{}" {
		t.Fatal(string(raw), e)
	}
	raw, e = MergeMeta([]byte(`{"a":1,"b":2}`), []byte(`{"b":null,"c":3}`))
	if e != nil || string(raw) != `{"a":1,"c":3}` {
		t.Fatal(string(raw), e)
	}
}
func TestServiceDecodeContentSourceSTANDARDAndPrecedence(t *testing.T) {
	x, b64 := "x", "eA=="
	if _, e := DecodeContent(&x, &b64); e == nil {
		t.Fatal("both")
	}
	hi := "aGk="
	got, e := DecodeContent(nil, &hi)
	if e != nil || string(got) != "hi" {
		t.Fatal(string(got), e)
	}
	got, e = DecodeContent(nil, nil)
	if e != nil || got != nil {
		t.Fatal(got, e)
	}
	empty := ""
	got, e = DecodeContent(&empty, nil)
	if e != nil || got == nil || len(got) != 0 {
		t.Fatal(got, e)
	}
	for _, c := range [][2]string{{"!AAA!", "Invalid symbol 33, offset 4."}, {"AAAAA", "Invalid input length: 5"}, {"AA", "Invalid padding"}, {"AB==", "Invalid last symbol 66, offset 1."}, {"AA\n=", "Invalid symbol 10, offset 2."}} {
		_, e := DecodeContent(nil, &c[0])
		if e == nil || e.Error() != "invalid: invalid base64: "+c[1] {
			t.Error(c, e)
		}
	}
	trim := "\u0085 aGk= \u0085"
	got, e = DecodeContent(nil, &trim)
	if e != nil || string(got) != "hi" {
		t.Fatal(string(got), e)
	}
}
