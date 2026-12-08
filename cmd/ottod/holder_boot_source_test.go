package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

// Source-only regression: no child, provider, profile, socket or GUI is opened.
func TestTrustedOttodEntriesBindDurableHoldersToCurrentExecutable(t *testing.T) {
	for _, path := range []string{"cmd/ottod/main.go", "cmd/ottod/desktop_owned.go"} {
		t.Run(path, func(t *testing.T) {
			tree, err := parser.ParseFile(token.NewFileSet(), pluginBootSourcePath(path), nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			found := 0
			ast.Inspect(tree, func(n ast.Node) bool {
				kv, ok := n.(*ast.KeyValueExpr)
				if !ok {
					return true
				}
				key, ok := kv.Key.(*ast.Ident)
				if !ok || key.Name != "SessionHolders" {
					return true
				}
				found++
				call, ok := kv.Value.(*ast.CallExpr)
				if !ok || len(call.Args) != 1 {
					t.Error("holder capability omitted")
					return true
				}
				selector, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || selector.Sel.Name != "SessionHoldersForExecutable" {
					t.Error("wrong holder factory")
					return true
				}
				argument, ok := call.Args[0].(*ast.Ident)
				if !ok || argument.Name != "executable" {
					t.Error("holder factory must receive captured current ottod executable")
				}
				return true
			})
			if found != 1 {
				t.Fatalf("expected one explicit holder capability, got %d", found)
			}
		})
	}
}
