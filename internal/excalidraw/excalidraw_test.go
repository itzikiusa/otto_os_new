package excalidraw

import (
	"os"
	"otto/internal/orderedjson"
	"reflect"
	"strings"
	"testing"
)

func board(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/source-board.json")
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(raw))
}
func decode(t *testing.T, raw string) *orderedjson.Object {
	t.Helper()
	v, e := orderedjson.Decode([]byte(raw))
	if e != nil {
		t.Fatal(e)
	}
	return v.(*orderedjson.Object)
}
func field(v any, key string) any {
	if o, ok := v.(*orderedjson.Object); ok {
		x, _ := o.Get(key)
		return x
	}
	return nil
}
func ids(values []any) []string {
	out := []string{}
	for _, e := range values {
		if id, ok := ElementID(e); ok {
			out = append(out, id)
		}
	}
	return out
}
func TestSourceSplitHidesInexpressibleElementsAndFiles(t *testing.T) {
	view, keep := Split(board(t))
	if strings.Contains(view, "base64") || strings.Contains(view, "seed") {
		t.Fatal(view)
	}
	v := decode(t, view)
	els := field(v, "elements").([]any)
	if got := ids(els); !reflect.DeepEqual(got, []string{"r1", "r2", "a1"}) {
		t.Fatal(got)
	}
	if field(field(els[0], "label"), "text") != "API" || field(field(els[2], "start"), "id") != "r1" || field(field(els[2], "end"), "id") != "r2" {
		t.Fatal(view)
	}
	if _, ok := els[2].(*orderedjson.Object).Get("points"); ok {
		t.Fatal("arrow points exposed")
	}
	if got := ids(keep.Elements); !reflect.DeepEqual(got, []string{"img", "a2", "fd", "ln", "free"}) {
		t.Fatal(got)
	}
	if _, ok := keep.Extras.Get("files"); !ok {
		t.Fatal("files lost")
	}
	if _, ok := keep.Extras.Get("appState"); !ok {
		t.Fatal("appState lost")
	}
}
func TestSourceMergeRestoresKeptElementsWithoutDuplicates(t *testing.T) {
	_, keep := Split(board(t))
	agent := `{"type":"excalidraw","elements":[{"type":"rectangle","id":"r1","x":0,"y":0,"label":{"text":"API v2"}},{"type":"rectangle","id":"img","x":1,"y":1},{"type":"rectangle","id":"new","x":5,"y":5}]}`
	merged := decode(t, Merge(agent, keep))
	els := field(merged, "elements").([]any)
	if got := ids(els); !reflect.DeepEqual(got, []string{"r1", "new", "img", "a2", "fd", "ln", "free"}) {
		t.Fatal(got)
	}
	if field(els[2], "type") != "image" || field(field(field(merged, "files"), "f1"), "dataURL") != "data:image/png;base64,AAAA" || field(field(merged, "appState"), "viewBackgroundColor") != "#fafafa" {
		t.Fatal(merged)
	}
}
func TestSourceSplitMergePassthroughForPlainOrInvalidSources(t *testing.T) {
	view, keep := Split("not json")
	if view != "not json" || !keep.Empty() || Merge("whatever", keep) != "whatever" {
		t.Fatal(view, keep)
	}
	_, keep = Split("{\n  \"type\": \"excalidraw\",\n  \"version\": 2,\n  \"source\": \"otto\",\n  \"elements\": []\n}\n")
	if len(keep.Elements) != 0 {
		t.Fatal(keep)
	}
	_, keep = Split(board(t))
	if Merge("oops", keep) != "oops" {
		t.Fatal("invalid agent result changed")
	}
}
func TestSourceFixedPointBindingsAndMalformedEndpointPrecedence(t *testing.T) {
	source := `{"elements":[{"type":"text","id":"t","containerId":"a"},{"type":"arrow","id":"a","startBinding":{"elementId":"img"}},{"type":"image","id":"img"},{"type":"arrow","id":"wrong","start":{"id":null},"startBinding":{"elementId":"r"}},{"type":"rectangle","id":"r"}]}`
	view, keep := Split(source)
	if got := ids(keep.Elements); !reflect.DeepEqual(got, []string{"t", "a", "img", "wrong"}) {
		t.Fatal(view, got)
	}
	// Present null simple endpoint suppresses full endpoint, matching Option.or_else.
	if got := ids(field(decode(t, view), "elements").([]any)); !reflect.DeepEqual(got, []string{"r"}) {
		t.Fatal(view, got)
	}
}
func TestSourceOrderedNumbersAndKeepOwnership(t *testing.T) {
	view, keep := Split(`{"custom":{"u":18446744073709551615,"f":1e0,"z":-0},"elements":[{"type":"rectangle","id":"r","x":18446744073709551615,"y":-0,"width":1e0}]}`)
	if !strings.Contains(view, `"x": 18446744073709551615`) || !strings.Contains(view, `"y": -0.0`) || !strings.Contains(view, `"width": 1.0`) {
		t.Fatal(view)
	}
	first := Merge(`{"elements":[],"files":{"same":"agent"}}`, keep)
	second := Merge(`{"elements":[]}`, keep)
	if !strings.Contains(first, `"custom":{"u":18446744073709551615,"f":1.0,"z":-0.0}`) || !strings.Contains(second, `"custom"`) {
		t.Fatal(first, second)
	}
	if _, ok := keep.Extras.Get("elements"); ok {
		t.Fatal("merge mutated keep")
	}
}
