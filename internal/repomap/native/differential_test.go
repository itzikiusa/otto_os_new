package native

import (
	"encoding/json"
	golang "github.com/tree-sitter/tree-sitter-go/bindings/go"
	javascript "github.com/tree-sitter/tree-sitter-javascript/bindings/go"
	python "github.com/tree-sitter/tree-sitter-python/bindings/go"
	rust "github.com/tree-sitter/tree-sitter-rust/bindings/go"
	typescript "github.com/tree-sitter/tree-sitter-typescript/bindings/go"
	"os"
	"testing"
)

// Goldens come from source_oracle.py, a separate source-core 0.27.0 C process.
// They must never be regenerated from the production 0.27.1 adapter.
func TestLatestCoreAgainstSourceASTGoldens(t *testing.T) {
	data, err := os.ReadFile("../testdata/source-core-0.27.0.json")
	if err != nil {
		t.Fatal(err)
	}
	var golden struct {
		SourceCore string `json:"source_core"`
		Fixtures   []struct{ Ext, Source, Sexp string }
	}
	if err = json.Unmarshal(data, &golden); err != nil {
		t.Fatal(err)
	}
	if golden.SourceCore != "0.27.0" || len(golden.Fixtures) != 12 {
		t.Fatalf("unexpected source oracle metadata: %+v", golden)
	}
	for _, fixture := range golden.Fixtures {
		t.Run(fixture.Ext+"/"+fixture.Source, func(t *testing.T) {
			var language *Language
			switch fixture.Ext {
			case "rs":
				language = NewLanguage(rust.Language())
			case "ts":
				language = NewLanguage(typescript.LanguageTypescript())
			case "tsx":
				language = NewLanguage(typescript.LanguageTSX())
			case "js":
				language = NewLanguage(javascript.Language())
			case "py":
				language = NewLanguage(python.Language())
			case "go":
				language = NewLanguage(golang.Language())
			default:
				t.Fatal(fixture.Ext)
			}
			parser := NewParser()
			defer parser.Close()
			if err := parser.SetLanguage(language); err != nil {
				t.Fatal(err)
			}
			tree := parser.Parse([]byte(fixture.Source), nil)
			if tree == nil {
				t.Fatal("parse failed")
			}
			defer tree.Close()
			if got := tree.RootNode().ToSexp(); got != fixture.Sexp {
				t.Fatalf("latest core AST differs from source core\nsource: %s\nlatest: %s", fixture.Sexp, got)
			}
		})
	}
}
