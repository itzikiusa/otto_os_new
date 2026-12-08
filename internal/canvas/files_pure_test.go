package canvas

import (
	"otto/internal/orderedjson"
	"reflect"
	"strings"
	"testing"
)

func TestActualSourceImagePureOracle(t *testing.T) {
	cases, expected := corpus(t)
	compared := 0
	for _, c := range cases {
		if c.Op != "files" {
			continue
		}
		compared++
		t.Run(c.Name, func(t *testing.T) {
			source := caseString(c, "source")
			ext := externalizeFiles(source)
			contents := map[string]string{}
			for _, f := range ext.Files {
				contents[f.SHA256] = f.DataURL
			}
			got := map[string]any{"has_inline": hasInlineFiles(source), "doc": ext.Doc, "format": ext.Format, "files": ext.Files, "refs": ext.Refs, "rehydrated": rehydrateFiles(ext.Doc, contents)}
			assertOracle(t, got, expected[c.Name])
		})
	}
	if compared != 4 {
		t.Fatal(compared)
	}
}
func TestSourceImageByteScanAndExternalizationBoundaries(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want bool
	}{{`{"dataURL":"data:x"}`, true}, {`{"dataURL":\t"data:x"}`, false}, {`{"dataURL":"http:x"}`, false}, {`{"source":"{\"dataURL\": \"data:x\"}"}`, true}} {
		if got := hasInlineFiles(tc.raw); got != tc.want {
			t.Fatal(tc, got)
		}
	}
	digest := strings.Repeat("A", 64)
	got := scanRefs(`prefix otto-canvas-file:` + digest + `tail otto-canvas-file:` + digest + ` otto-canvas-file:not-a-digest`)
	if !reflect.DeepEqual(got, []string{digest}) {
		t.Fatal(got)
	}
	// externalize_files itself accepts a string dataURL; prepare_doc's separate
	// byte-scan gate is what skips a document lacking any data: payload.
	source := `{"format":"excalidraw","source":"{\"files\":{\"f\":{\"dataURL\":\"http:x\"}}}"}`
	if hasInlineFiles(source) {
		t.Fatal("non-data payload triggered prep scan")
	}
	ext := externalizeFiles(source)
	if len(ext.Files) != 1 || ext.Files[0].DataURL != "http:x" {
		t.Fatal(ext)
	}
}
func TestSourceImageRehydrationLeavesMissingRefsAndUsesExactMarkerTail(t *testing.T) {
	source := `{"format":"other","source":"{\"files\":{\"f\":{\"dataURL\":\"otto-canvas-file:short\"},\"missing\":{\"dataURL\":\"otto-canvas-file:missing\"}}}"}`
	out := rehydrateFiles(source, map[string]string{"short": "data:x"})
	outer, err := orderedjson.Decode([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	inner, err := orderedjson.Decode([]byte(canvasValue(outer, "source").(string)))
	if err != nil {
		t.Fatal(err)
	}
	files := canvasValue(inner, "files")
	if canvasValue(canvasValue(files, "f"), "dataURL") != "data:x" || canvasValue(canvasValue(files, "missing"), "dataURL") != "otto-canvas-file:missing" {
		t.Fatal(out)
	}
}

func TestSourceInlineAndRefScansNeedNoParse(t *testing.T) {
	image := "data:image/png;base64,AAAA"
	doc := `{"source":"{\"files\":{\"f1\":{\"dataURL\":\"` + image + `\"}}}"}`
	if !hasInlineFiles(doc) {
		t.Fatal("escaped inside source")
	}
	if !hasInlineFiles(`{"dataURL": "data:x"}`) {
		t.Fatal("direct inline dataURL")
	}
	if hasInlineFiles(`{"text":"dataURL is data: here"}`) {
		t.Fatal("prose triggered inline file")
	}
	sha := strings.Repeat("a", 64)
	refd := strings.ReplaceAll(doc, image, FileRefPrefix+sha)
	if hasInlineFiles(refd) {
		t.Fatal("reference triggered inline file")
	}
	if got := scanRefs(refd); !reflect.DeepEqual(got, []string{sha}) {
		t.Fatal(got)
	}
	if got := scanRefs(FileRefPrefix + "xyz"); len(got) != 0 {
		t.Fatal(got)
	}
}
