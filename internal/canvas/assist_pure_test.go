package canvas

import (
	"encoding/json"
	"otto/internal/orderedjson"
	"strings"
	"testing"
)

func TestSourcePromptHasSentinelAndFile(t *testing.T) {
	p := buildAssistPrompt("a login flow", "mermaid", "canvas.mermaid", "flowchart TD\n")
	for _, want := range []string{"OTTO_TASK: canvas_assist", "canvas.mermaid", "MERMAID file", "sequenceDiagram", "classDiagram", "a login flow"} {
		if !strings.Contains(p, want) {
			t.Fatal(want, p)
		}
	}
}
func TestSourceExcalidrawPromptPointsAtJSONFile(t *testing.T) {
	p := buildAssistPrompt("arch", "excalidraw", "canvas.json", "{}")
	for _, want := range []string{"canvas.json", "SIMPLIFIED ELEMENTS", "EXCALIDRAW canvas"} {
		if !strings.Contains(p, want) {
			t.Fatal(want, p)
		}
	}
}
func TestSourceBaseAndFormatDefaults(t *testing.T) {
	for _, tc := range []struct {
		doc  any
		want string
	}{{nil, "mermaid"}, {map[string]any{"format": "excalidraw"}, "excalidraw"}, {map[string]any{"format": "d2"}, "d2"}, {map[string]any{"format": "weird"}, "mermaid"}} {
		if got := docFormat(tc.doc); got != tc.want {
			t.Fatal(got, tc.want)
		}
	}
	for _, tc := range []struct{ format, want, file string }{{"mermaid", "flowchart", "canvas.mermaid"}, {"excalidraw", "elements", "canvas.json"}, {"d2", "direction", "canvas.d2"}} {
		if !strings.Contains(baseSource(tc.format), tc.want) || fileName(tc.format) != tc.file {
			t.Fatal(tc)
		}
	}
}
func TestSourceD2PromptPointsAtD2File(t *testing.T) {
	p := buildAssistPrompt("payments arch", "d2", "canvas.d2", "direction: right\n")
	for _, want := range []string{"OTTO_TASK: canvas_assist", "canvas.d2", "D2 file", "sql_table", "payments arch"} {
		if !strings.Contains(p, want) {
			t.Fatal(want, p)
		}
	}
}
func TestSourceCurrentSourcePrefersDocThenBase(t *testing.T) {
	doc := map[string]any{"type": "otto-canvas", "format": "mermaid", "source": "flowchart LR\n  A-->B"}
	if got := currentSource(doc, "mermaid"); got != "flowchart LR\n  A-->B" {
		t.Fatal(got)
	}
	if got := currentSource(map[string]any{"source": "  "}, "mermaid"); got != baseSource("mermaid") {
		t.Fatal(got)
	}
}
func TestSourceResultForRoutesByFormat(t *testing.T) {
	m := resultFor("mermaid", "flowchart TD\n  A-->B", "done")
	if m.Mermaid == nil || *m.Mermaid != "flowchart TD\n  A-->B" || m.Excalidraw != nil || m.Format != "mermaid" || m.Note != "done" {
		t.Fatal(m)
	}
	x := resultFor("excalidraw", `{"elements":[{"type":"rectangle"}]}`, "ok")
	if x.Excalidraw == nil || x.Mermaid != nil || x.Format != "excalidraw" {
		t.Fatal(x)
	}
	d := resultFor("d2", "direction: right\na -> b", "drawn")
	if d.D2 == nil || *d.D2 != "direction: right\na -> b" || d.Mermaid != nil || d.Excalidraw != nil || d.Format != "d2" {
		t.Fatal(d)
	}
}
func TestSourceParsePrefersMermaidFence(t *testing.T) {
	r := parseAssist("Here you go.\n\n```mermaid\nsequenceDiagram\n  A->>B: hi\n```")
	if r.Mermaid == nil || *r.Mermaid != "sequenceDiagram\n  A->>B: hi" || r.Excalidraw != nil || r.Note != "Here you go." {
		t.Fatal(r)
	}
}
func TestSourceParsePrefersD2Fence(t *testing.T) {
	r := parseAssist("Drew it.\n\n```d2\ndirection: right\na -> b: hi\n```")
	if r.D2 == nil || *r.D2 != "direction: right\na -> b: hi" || r.Mermaid != nil || r.Excalidraw != nil || r.Note != "Drew it." {
		t.Fatal(r)
	}
}
func TestSourceParseExcalidrawElements(t *testing.T) {
	r := parseAssist("Drawn.\n\n```json\n{\"elements\":[{\"type\":\"rectangle\",\"id\":\"a\",\"x\":0,\"y\":0}]}\n```")
	if r.Excalidraw == nil || r.Mermaid != nil || r.Note != "Drawn." {
		t.Fatal(r)
	}
}
func TestSourceParseSkipsDecoyObjectsBeforeDiagram(t *testing.T) {
	r := parseAssist(`Your config {"name":"svc","version":"1.0.0"} and {} are fine. {"elements":[{"type":"rectangle","id":"a","x":0,"y":0}]}`)
	if r.Excalidraw == nil {
		t.Fatal(r)
	}
	r = parseAssist(`Decoy {"nodes":[]} first, then {"nodes":[{"id":"a"}],"edges":[]}`)
	if len(r.Nodes) != 1 {
		t.Fatal(r)
	}
}
func TestSourceParseUnstructuredKeepsNote(t *testing.T) {
	raw := "I couldn't draw that, here's why..."
	r := parseAssist(raw)
	if r.Mermaid != nil || len(r.Nodes) != 0 || r.Note != raw {
		t.Fatal(r)
	}
}
func TestSourceBuildDocKeepsExistingExtras(t *testing.T) {
	base := map[string]any{"type": "otto-canvas", "version": json.Number("1"), "format": "d2", "source": "a", "sketch": true, "title": "T"}
	d := buildDoc(base, "d2", "a -> b")
	if canvasValue(d, "sketch") != true || canvasValue(d, "title") != "T" || canvasValue(d, "source") != "a -> b" || base["source"] != "a" {
		t.Fatal(d, base)
	}
	fresh := buildDoc(nil, "mermaid", "flowchart TD")
	if canvasValue(fresh, "type") != "otto-canvas" || canvasValue(fresh, "format") != "mermaid" {
		t.Fatal(fresh)
	}
}
func TestSourceLargeSourceIsNotInlinedInPrompt(t *testing.T) {
	big := strings.Repeat("x", 12001)
	p := buildAssistPrompt("go", "excalidraw", "canvas.json", big)
	if strings.Contains(p, big) || !strings.Contains(p, "READ the file") || !strings.Contains(p, "keeps them automatically") {
		t.Fatal(p)
	}
	if inlineSource(strings.Repeat("é", 6000)) != strings.Repeat("é", 6000) {
		t.Fatal("threshold must count bytes exactly")
	}
	if !strings.Contains(inlineSource(strings.Repeat("é", 6001)), "12002 bytes") {
		t.Fatal("threshold must count UTF8 bytes")
	}
}
func TestSourcePureReplyNumbersAndFallbackEdges(t *testing.T) {
	r := resultFor("excalidraw", `{"u":18446744073709551615,"n":-0,"f":1e0,"overflow":18446744073709551616}`, "ok")
	if r.Excalidraw == nil {
		t.Fatal(r)
	}
	got := string(*r.Excalidraw)
	for _, want := range []string{`"u":18446744073709551615`, `"n":-0.0`, `"f":1.0`, `"overflow":1.8446744073709552e+19`} {
		if !strings.Contains(got, want) {
			t.Fatal(want, got)
		}
	}
	r = parseAssist("```mermaid\nflowchart TD\n```\n```d2\na -> b\n```")
	if r.D2 == nil || r.Mermaid != nil || r.Note != "Updated the canvas." {
		t.Fatal(r)
	}
}

func TestSourceBuildDocRetainsInputMemberOrder(t *testing.T) {
	v, err := orderedjson.Decode([]byte(`{"z":1,"source":"old","format":"d2","a":2}`))
	if err != nil {
		t.Fatal(err)
	}
	got, err := orderedjson.Marshal(buildDoc(v, "d2", "new"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `{"z":1,"source":"new","format":"d2","a":2,"type":"otto-canvas","version":1}` {
		t.Fatal(string(got))
	}
}
