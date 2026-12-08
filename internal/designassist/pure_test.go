package designassist

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestSourceModesParseAndCritiqueNeverEdits(t *testing.T) {
	m, e := ParseMode(nil)
	if e != nil || m != Refine {
		t.Fatal(m, e)
	}
	for _, tc := range []struct {
		in   string
		want Mode
	}{{" a11y ", A11y}, {"generate", Generate}} {
		m, e = ParseMode(&tc.in)
		if e != nil || m != tc.want {
			t.Fatal(m, e)
		}
	}
	for _, v := range []string{"variant", "paint"} {
		if _, e := ParseMode(&v); e == nil {
			t.Fatal(v)
		}
	}
	if Critique.Edits() || !A11y.Edits() || !Variant.Edits() {
		t.Fatal("mode edit policy")
	}
}
func TestSourceAdaptersPickAgentFile(t *testing.T) {
	h, e := AdapterFor("html", []byte("<p/>"))
	if e != nil || h.AgentFile != "design.html" || h.Fence != "html" {
		t.Fatal(h, e)
	}
	a, e := AdapterFor("scene3d", []byte(`{}`))
	if e != nil || a.AgentFile != "scene.json" {
		t.Fatal(a, e)
	}
	a, e = AdapterFor("otto-site", []byte(`{}`))
	if e != nil || a.Fence != "json" {
		t.Fatal(a, e)
	}
	for _, f := range []string{"png", "nope"} {
		if _, e = AdapterFor(f, []byte("x")); e == nil {
			t.Fatal(f)
		}
	}
	doc := []byte(`{"type":"otto-canvas","version":1,"format":"d2","source":"a -> b","section":"x"}`)
	c, e := AdapterFor("otto-canvas", doc)
	if e != nil || c.AgentFile != "source.d2" || c.CanvasInner == nil || *c.CanvasInner != "d2" || c.Source(doc) != "a -> b" {
		t.Fatal(c, e)
	}
	b, e := c.Wrap(doc, "a -> c")
	var p map[string]any
	if e != nil || json.Unmarshal(b, &p) != nil || p["source"] != "a -> c" || p["section"] != "x" || p["format"] != "d2" {
		t.Fatal(string(b), e)
	}
	c, e = AdapterFor("otto-canvas", []byte(`{"type":"otto-canvas"}`))
	if e != nil || c.AgentFile != "source.mmd" || c.Source([]byte(`{"type":"otto-canvas"}`)) != "flowchart TD\n" {
		t.Fatal(c, e)
	}
	ex, e := AdapterFor("otto-canvas", []byte(`{"format":"excalidraw"}`))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = ex.Wrap([]byte(`{}`), "not json"); e == nil {
		t.Fatal("invalid excalidraw accepted")
	}
	if _, e = ex.Wrap([]byte(`{}`), `{"type":"excalidraw"}`); e != nil {
		t.Fatal(e)
	}
}
func TestSourceSummariesTermsAndRefs(t *testing.T) {
	if s := SummaryLine("\n  Made it bolder [R1].\nmore"); s == nil || *s != "Made it bolder [R1]." {
		t.Fatal(s)
	}
	if SummaryLine("```html\n") != nil {
		t.Fatal("fence summary")
	}
	if got := PromptTerms("Make the hero bolder with testimonials, please 2024", 3); !reflect.DeepEqual(got, []string{"testimonials", "bolder", "hero"}) {
		t.Fatal(got)
	}
	id, n, ok := ParseRefSpec("A1@v3")
	if !ok || id != "A1" || n == nil || *n != 3 {
		t.Fatal(id, n, ok)
	}
	id, n, ok = ParseRefSpec("otto://design/A1")
	if !ok || id != "A1" || n != nil {
		t.Fatal(id, n, ok)
	}
	if _, _, ok = ParseRefSpec("bad id!"); ok {
		t.Fatal("bad reference")
	}
}
func TestSourceFindingsBoundedObjects(t *testing.T) {
	rows := []any{}
	for i := 0; i < 40; i++ {
		rows = append(rows, map[string]any{"rule": i})
	}
	b, _ := json.Marshal(rows)
	if got := ParseFindings(b); len(got) != 20 {
		t.Fatal(len(got))
	}
	if got := ParseFindings([]byte(`{"findings":[{"a":1},2]}`)); len(got) != 1 {
		t.Fatal(got)
	}
	if len(ParseFindings([]byte("nope"))) != 0 {
		t.Fatal("invalid findings")
	}
	b, _ = json.Marshal([]any{map[string]any{"a": strings.Repeat("x", 2048)}})
	if len(ParseFindings(b)) != 0 {
		t.Fatal("oversize finding")
	}
}
func TestSourceLearningModeAndStoredSession(t *testing.T) {
	if LearningMode([]byte(`{}`)) != "suggest" || LearningMode([]byte(`{"design_learning":"off"}`)) != "off" {
		t.Fatal("learning mode")
	}
	meta := []byte(`{"assist":{"session_id":"s1","provider":"claude"}}`)
	if s := StoredSession(meta, "claude"); s == nil || *s != "s1" {
		t.Fatal(s)
	}
	if StoredSession(meta, "codex") != nil || StoredSession([]byte(`{}`), "claude") != nil {
		t.Fatal("cross provider resume")
	}
}
