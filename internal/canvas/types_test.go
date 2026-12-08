package canvas

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSourceRawDocumentKeepsWhitespaceNumbersDuplicatesAndEscapes(t *testing.T) {
	doc := `{ "one": 1.00, "large":18446744073709551615, "overflow":1e999, "duplicate":1,"duplicate":2,"escaped":"\u003c\ud800" }`
	var req CreateSceneReq
	if err := json.Unmarshal([]byte(`{"title":"raw","doc":`+doc+`}`), &req); err != nil {
		t.Fatal(err)
	}
	if RawDoc(req.Doc) != doc {
		t.Fatalf("raw token changed: %s", req.Doc)
	}
	var patch UpdateSceneReq
	if err := json.Unmarshal([]byte(`{"doc":`+doc+`}`), &patch); err != nil {
		t.Fatal(err)
	}
	if RawDoc(patch.Doc) != doc {
		t.Fatalf("raw patch token changed: %s", patch.Doc)
	}
}
func TestSourceRawRequestMissingNullDuplicatesAndTypes(t *testing.T) {
	for _, raw := range []string{`{"title":"T"}`, `{"title":"T","doc":null}`, `["T"]`, `["T",null]`} {
		var req CreateSceneReq
		if err := json.Unmarshal([]byte(raw), &req); err != nil || req.Doc != nil {
			t.Fatal(raw, req, err)
		}
	}
	for _, raw := range []string{`{}`, `{"title":null}`, `{"title":1}`, `{"title":"A","title":"B"}`, `{"title":"A","doc":null,"doc":{}}`, `{"title":"A","provider":1}`} {
		var req CreateSceneReq
		if err := json.Unmarshal([]byte(raw), &req); err == nil {
			t.Fatal("accepted invalid/duplicate known field", raw)
		}
	}
	var patch UpdateSceneReq
	if err := json.Unmarshal([]byte(`{"doc":null,"title":null,"future":{"a":1},"future":{"a":2}}`), &patch); err != nil || patch.Doc != nil || patch.Title != nil {
		t.Fatal(patch, err)
	}
	if err := json.Unmarshal([]byte(`{"doc":true}`), &patch); err != nil || RawDoc(patch.Doc) != "true" {
		t.Fatal(patch, err)
	}
	if err := json.Unmarshal([]byte(`{"doc":[1,]}`), &patch); err == nil {
		t.Fatal("accepted malformed raw JSON")
	}
}
func TestSourceEmptyDocAndAssistWireOmissions(t *testing.T) {
	raw, err := json.Marshal(EmptyDoc("Scene <title>"))
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err = json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if v["type"] != "otto-canvas" || v["version"] != float64(1) || v["format"] != "mermaid" || v["source"] != "" || v["title"] != "Scene <title>" {
		t.Fatal(v)
	}
	out, err := json.Marshal(resultFor("mermaid", "flowchart TD", "done"))
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != `{"mermaid":"flowchart TD","format":"mermaid","nodes":[],"edges":[],"note":"done"}` {
		t.Fatal(string(out))
	}
	out, err = json.Marshal(resultFor("excalidraw", "null", "ok"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"excalidraw":null`) || !strings.Contains(string(out), `"mermaid":null`) {
		t.Fatal(string(out))
	}
	out, err = json.Marshal(resultFor("excalidraw", "not-json", "bad"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), `"excalidraw":`) {
		t.Fatal("invalid source must omit optional value", string(out))
	}
}
func TestSourceRawLargeDocumentDoesNotMaterializeItsMembers(t *testing.T) {
	// An invalid Value number is legal RawValue text. A large nested document
	// must follow the same scan-only contract rather than a Value parser.
	doc := `{"payload":"` + strings.Repeat("x", 1024*1024+1) + `","huge":1e999}`
	var req CreateSceneReq
	if err := json.Unmarshal([]byte(`{"title":"Large","doc":`+doc+`}`), &req); err != nil || RawDoc(req.Doc) != doc {
		t.Fatal("large raw scan", err)
	}
}
