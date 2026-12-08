package canvas

import (
	"encoding/json"
	"fmt"
	"os"
	"otto/internal/excalidraw"
	"otto/internal/orderedjson"
	"reflect"
	"testing"
)

type sourcePureCase struct {
	Name, Op string
	Fields   map[string]json.RawMessage
}

func corpus(t *testing.T) ([]sourcePureCase, map[string]json.RawMessage) {
	t.Helper()
	raw, err := os.ReadFile("testdata/canvas-pure-inputs.json")
	if err != nil {
		t.Fatal(err)
	}
	var inputs []map[string]json.RawMessage
	if err = json.Unmarshal(raw, &inputs); err != nil {
		t.Fatal(err)
	}
	cases := []sourcePureCase{}
	for _, m := range inputs {
		var c sourcePureCase
		_ = json.Unmarshal(m["name"], &c.Name)
		_ = json.Unmarshal(m["op"], &c.Op)
		c.Fields = m
		cases = append(cases, c)
	}
	raw, err = os.ReadFile("testdata/canvas-pure-source.json")
	if err != nil {
		t.Fatal("actual coordinator source output required", err)
	}
	var outputs []struct {
		Name   string
		Result json.RawMessage
	}
	if err = json.Unmarshal(raw, &outputs); err != nil {
		t.Fatal(err)
	}
	expected := map[string]json.RawMessage{}
	for _, c := range outputs {
		if _, exists := expected[c.Name]; exists {
			t.Fatal("duplicate oracle name", c.Name)
		}
		expected[c.Name] = c.Result
	}
	if len(cases) != 61 || len(expected) != 61 {
		t.Fatal("source corpus count changed", len(cases), len(expected))
	}
	return cases, expected
}
func caseString(c sourcePureCase, key string) string {
	var s string
	_ = json.Unmarshal(c.Fields[key], &s)
	return s
}
func docText(raw json.RawMessage) any {
	if raw == nil {
		return nil
	}
	return string(raw)
}
func sourcePureResult(t *testing.T, c sourcePureCase) any {
	t.Helper()
	switch c.Op {
	case "create_req":
		var r CreateSceneReq
		if err := r.UnmarshalJSON([]byte(caseString(c, "raw"))); err != nil {
			return map[string]any{"ok": false, "error": err.Error()}
		}
		return map[string]any{"ok": true, "title": r.Title, "doc_text": docText(r.Doc), "story_id": r.StoryID, "provider": r.Provider, "section": r.Section}
	case "update_req":
		var r UpdateSceneReq
		if err := r.UnmarshalJSON([]byte(caseString(c, "raw"))); err != nil {
			return map[string]any{"ok": false, "error": err.Error()}
		}
		return map[string]any{"ok": true, "title": r.Title, "doc_text": docText(r.Doc), "thumbnail": r.Thumbnail, "provider": r.Provider, "section": r.Section, "story_id": r.StoryID}
	case "empty_doc":
		doc := EmptyDoc(caseString(c, "title"))
		raw, err := orderedjson.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		return map[string]any{"doc": doc, "doc_text": string(raw)}
	case "split":
		view, keep := excalidraw.Split(caseString(c, "source"))
		var merged any
		if _, ok := c.Fields["agent"]; ok {
			merged = excalidraw.Merge(caseString(c, "agent"), keep)
		}
		return map[string]any{"view": view, "kept": keep.Elements, "extras": keep.Extras, "empty": keep.Empty(), "merged": merged}
	case "helpers":
		var doc any
		if raw, ok := c.Fields["doc"]; ok {
			var err error
			doc, err = orderedjson.Decode(raw)
			if err != nil {
				t.Fatal(err)
			}
		}
		format := caseString(c, "format")
		if _, ok := c.Fields["format"]; !ok {
			format = "mermaid"
		}
		source := caseString(c, "source")
		built := buildDoc(doc, format, source)
		raw, err := orderedjson.Marshal(built)
		if err != nil {
			t.Fatal(err)
		}
		return map[string]any{"format": docFormat(doc), "current": currentSource(doc, format), "base": baseSource(format), "file": fileName(format), "built": built, "built_text": string(raw), "inline": inlineSource(source)}
	case "result":
		return resultFor(caseString(c, "format"), caseString(c, "source"), caseString(c, "note"))
	case "parse":
		return parseAssist(caseString(c, "raw"))
	case "prompt":
		return map[string]any{"prompt": buildAssistPrompt(caseString(c, "request"), caseString(c, "format"), caseString(c, "file"), caseString(c, "source"))}
	default:
		t.Fatal("unimplemented Phase1 oracle op", c.Op)
		return nil
	}
}
func normalizeOracle(v any) any {
	switch x := v.(type) {
	case *orderedjson.Object:
		m := map[string]any{}
		x.Range(func(k string, item any) bool { m[k] = normalizeOracle(item); return true })
		return m
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = normalizeOracle(item)
		}
		return out
	default:
		return x
	}
}
func assertOracle(t *testing.T, got any, want json.RawMessage) {
	t.Helper()
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	a, err := orderedjson.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	b, err := orderedjson.Decode(want)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(normalizeOracle(a), normalizeOracle(b)) {
		t.Fatalf("source differential\n got: %s\nwant: %s", raw, want)
	}
}
func TestActualSourcePhase1Oracle(t *testing.T) {
	cases, expected := corpus(t)
	compared, pending := 0, 0
	for _, c := range cases {
		if c.Op == "files" {
			pending++
			continue
		}
		compared++
		t.Run(c.Name, func(t *testing.T) { assertOracle(t, sourcePureResult(t, c), expected[c.Name]) })
	}
	if compared != 57 || pending != 4 {
		t.Fatal(compared, pending)
	}
	t.Log(fmt.Sprintf("Compared%d implemented Phase1 source cases; %d image-pure cases are compared separately in TestActualSourceImagePureOracle", compared, pending))
}
