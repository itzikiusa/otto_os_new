//go:build ignore

// Mechanical refactor evidence only: no application or network execution.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
)

func main() {
	output := map[string]map[string]string{}
	for _, path := range os.Args[1:] {
		if path == "--" {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			panic(err)
		}
		if filepath.Base(path) == "http_pool.go" || filepath.Base(path) == "pool.go" {
			ast.Inspect(file, func(node ast.Node) bool {
				if id, ok := node.(*ast.Ident); ok {
					switch id.Name {
					case "Pool":
						id.Name = "sourceHTTPPool"
					case "ConnectionFactory":
						id.Name = "sourceHTTPConnectionFactory"
					case "HTTP2Implementation":
						id.Name = "sourceHTTP2Implementation"
					}
				}
				return true
			})
		}
		functions := map[string]string{}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			name := fn.Name.Name
			if fn.Recv != nil {
				var recv bytes.Buffer
				if err := format.Node(&recv, token.NewFileSet(), fn.Recv.List[0].Type); err != nil {
					panic(err)
				}
				name = recv.String() + "." + name
			}
			var normalized bytes.Buffer
			if err := format.Node(&normalized, token.NewFileSet(), fn); err != nil {
				panic(err)
			}
			hash := sha256.Sum256(normalized.Bytes())
			functions[name] = hex.EncodeToString(hash[:])
		}
		key := filepath.Base(path)
		if key == "pool.go" {
			key = "http_pool.go"
		}
		output[key] = functions
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(output); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
