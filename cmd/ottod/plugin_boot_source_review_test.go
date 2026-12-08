package main

import (
	"context"
	"flag"
	"go/ast"
	"go/parser"
	"go/token"
	"otto/internal/daemon"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

var pluginBootReviewRoot = flag.String("plugin-boot-source-root", "", "private staged command sources for source-only boot activation checks")

func pluginBootSourcePath(path string) string {
	if *pluginBootReviewRoot != "" && strings.HasPrefix(path, "cmd/") {
		return filepath.Join(*pluginBootReviewRoot, path)
	}
	return filepath.Join("..", "..", path)
}
func TestTrustedLiveEntriesRestorePluginsWithoutChangingConstructorDefault(t *testing.T) {
	if (daemon.BootOptions{}).StartPlugins {
		t.Fatal("private constructors must retain explicit opt-in")
	}
	for _, tc := range []struct{ path, entry string }{{"cmd/ottod/main.go", "run"}, {"cmd/ottod/desktop_owned.go", "runOwnedDesktopDaemon"}, {"cmd/desktop/development_inproc.go", "runDevelopmentShell"}} {
		t.Run(tc.entry, func(t *testing.T) {
			tree, e := parser.ParseFile(token.NewFileSet(), pluginBootSourcePath(tc.path), nil, 0)
			if e != nil {
				t.Fatal(e)
			}
			var entry *ast.FuncDecl
			for _, node := range tree.Decls {
				if f, ok := node.(*ast.FuncDecl); ok && f.Name.Name == tc.entry {
					entry = f
				}
			}
			if entry == nil {
				t.Fatal("trusted live entry missing")
			}
			found := 0
			ast.Inspect(entry.Body, func(n ast.Node) bool {
				literal, ok := n.(*ast.CompositeLit)
				if !ok {
					return true
				}
				kind, ok := literal.Type.(*ast.SelectorExpr)
				if !ok || kind.Sel.Name != "BootOptions" {
					return true
				}
				pkg, ok := kind.X.(*ast.Ident)
				if !ok || pkg.Name != "daemon" {
					return true
				}
				found++
				enabled := false
				for _, field := range literal.Elts {
					if kv, ok := field.(*ast.KeyValueExpr); ok {
						if key, ok := kv.Key.(*ast.Ident); ok && key.Name == "StartPlugins" {
							value, ok := kv.Value.(*ast.Ident)
							enabled = ok && value.Name == "true"
						}
					}
				}
				if !enabled {
					t.Error("trusted actual served entry omits enabled-plugin boot recovery")
				}
				return true
			})
			if found != 1 {
				t.Fatalf("expected one explicit trusted boot options value, got%d", found)
			}
		})
	}
}
func TestPluginBootRemainsAfterActualListenerReadiness(t *testing.T) {
	path := pluginBootSourcePath("internal/daemon/server.go")
	tree, e := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if e != nil {
		t.Fatal(e)
	}
	var ready, start token.Pos
	guarded := false
	ast.Inspect(tree, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if ok {
			if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "close" && len(call.Args) == 1 {
				if member, ok := call.Args[0].(*ast.SelectorExpr); ok && member.Sel.Name == "ready" {
					ready = call.Pos()
				}
			}
			if member, ok := call.Fun.(*ast.SelectorExpr); ok && member.Sel.Name == "StartEnabled" {
				start = call.Pos()
			}
		}
		if conditional, ok := n.(*ast.IfStmt); ok {
			hasFlag, hasRecovery := false, false
			ast.Inspect(conditional.Cond, func(n ast.Node) bool {
				if member, ok := n.(*ast.SelectorExpr); ok && member.Sel.Name == "StartPlugins" {
					hasFlag = true
				}
				return true
			})
			ast.Inspect(conditional.Body, func(n ast.Node) bool {
				if member, ok := n.(*ast.SelectorExpr); ok && member.Sel.Name == "StartEnabled" {
					hasRecovery = true
				}
				return true
			})
			guarded = guarded || (hasFlag && hasRecovery)
		}
		return true
	})
	if ready == token.NoPos || start <= ready || !guarded {
		t.Fatal("plugin recovery must remain explicit and after listener readiness")
	}
	for _, path := range []string{pluginBootSourcePath("internal/daemon/application.go"), pluginBootSourcePath("internal/daemon/server.go")} {
		tree, e := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if e != nil {
			t.Fatal(e)
		}
		ast.Inspect(tree, func(n ast.Node) bool {
			if pair, ok := n.(*ast.KeyValueExpr); ok {
				if key, ok := pair.Key.(*ast.Ident); ok && key.Name == "StartPlugins" {
					if value, ok := pair.Value.(*ast.Ident); ok && value.Name == "true" {
						t.Error("constructor path silently activates user plugins")
					}
				}
			}
			return true
		})
	}
}
func TestPluginBootFlagPreservesCapturedPeerVersionAndEnvironment(t *testing.T) {
	base := daemon.BootOptions{StartPlugins: true, MCPToolsBinary: "captured-helper", Version: "captured-version", Environment: []string{"PATH=selected", "HOME=private"}}
	got, e := desktopPeerBootOptions(context.Background(), func(k string) (string, bool) {
		if k != "OTTO_DESKTOP_PEER_DESCRIPTOR" {
			t.Error("unexpected environment lookup", k)
		}
		return "", false
	}, "captured-helper", 123, base)
	if e != nil || !reflect.DeepEqual(got, base) {
		t.Fatalf("peer composition changed trusted boot selections: %v", e)
	}
}
