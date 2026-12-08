package designassist

import (
	"otto/internal/agentrun"
	"otto/internal/core"
	"testing"
)

func TestSourceFenceSharedFirstLanguage(t *testing.T) {
	if body, ok := agentrun.ExtractFenced("Done.\n```html\n<p>x</p>\n```", "html"); !ok || body != "<p>x</p>" {
		t.Fatal(body, ok)
	}
	if _, ok := agentrun.ExtractFenced("no fence", "html"); ok {
		t.Fatal("nonexistent fence")
	}
}
func TestSourceDocumentValidationCheapBeforeDeep(t *testing.T) {
	noDeep := func(string, []byte) error { return nil }
	reject := func(f string, _ []byte) error { return core.Error{Kind: core.Invalid, Detail: "deep " + f} }
	if e := validateDocumentWithDeep("html", []byte("<h1>x</h1>"), noDeep); e != nil {
		t.Fatal(e)
	}
	called := false
	if e := validateDocumentWithDeep("excalidraw", []byte(`[1]`), func(string, []byte) error { called = true; return nil }); e == nil || called {
		t.Fatal("invalid cheap content reached host", e, called)
	}
	scene := []byte(`{"type":"otto-scene3d","version":1,"objects":[]}`)
	if e := validateDocumentWithDeep("scene3d", scene, noDeep); e != nil {
		t.Fatal(e)
	}
	if e := validateDocumentWithDeep("scene3d", scene, reject); e == nil {
		t.Fatal("host rejection ignored")
	}
}
