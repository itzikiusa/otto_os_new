package native

import (
	rust "github.com/tree-sitter/tree-sitter-rust/bindings/go"
	"strings"
	"testing"
)

func TestSourceCoreVersionAndVendoredIntegrity(t *testing.T) {
	if CoreVersion() != "0.27.1" {
		t.Fatalf("latest stable core requires 0.27.1, got %s", CoreVersion())
	}
	if err := VerifyVendor(); err != nil {
		t.Fatal(err)
	}
}
func TestSourceCoreValidAndMalformedAST(t *testing.T) {
	parser := NewParser()
	defer parser.Close()
	if err := parser.SetLanguage(NewLanguage(rust.Language())); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ source, want, contains string }{{"fn f() {}", "(source_file (function_item name: (identifier) parameters: (parameters) body: (block)))", ""}, {"fn broken() { let x = ; }\nfn intact() {}", "", "(function_item name: (identifier)"}} {
		tree := parser.Parse([]byte(tc.source), nil)
		if tree == nil {
			t.Fatal("parse failed")
		}
		root := tree.RootNode()
		sexp := root.ToSexp()
		if tc.want != "" && sexp != tc.want {
			t.Fatalf("source %q => %s", tc.source, sexp)
		}
		if tc.contains != "" && (!strings.Contains(sexp, tc.contains) || !root.HasError()) {
			t.Fatalf("malformed source recovery lost AST/error: %s", sexp)
		}
		tree.Close()
	}
}
