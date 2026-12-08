package repomap

import (
	"strings"
	"unicode/utf8"

	golang "github.com/tree-sitter/tree-sitter-go/bindings/go"
	javascript "github.com/tree-sitter/tree-sitter-javascript/bindings/go"
	python "github.com/tree-sitter/tree-sitter-python/bindings/go"
	rust "github.com/tree-sitter/tree-sitter-rust/bindings/go"
	typescript "github.com/tree-sitter/tree-sitter-typescript/bindings/go"
	sitter "otto/internal/repomap/native"
)

type definition struct {
	name      string
	line      int
	signature string
}
type fileSymbols struct {
	rel  string
	defs []definition
	refs map[string]int
}

var defKinds = map[string]bool{"function_item": true, "struct_item": true, "enum_item": true, "trait_item": true, "impl_item": true, "mod_item": true, "type_item": true, "macro_definition": true, "function_declaration": true, "generator_function_declaration": true, "class_declaration": true, "abstract_class_declaration": true, "method_definition": true, "interface_declaration": true, "type_alias_declaration": true, "enum_declaration": true, "function_definition": true, "class_definition": true, "method_declaration": true, "type_spec": true}
var identKinds = map[string]bool{"identifier": true, "type_identifier": true, "field_identifier": true, "property_identifier": true}

func languageFor(ext string) *sitter.Language {
	switch ext {
	case "rs":
		return sitter.NewLanguage(rust.Language())
	case "ts":
		return sitter.NewLanguage(typescript.LanguageTypescript())
	case "tsx":
		return sitter.NewLanguage(typescript.LanguageTSX())
	case "js", "jsx", "mjs", "cjs":
		return sitter.NewLanguage(javascript.Language())
	case "py":
		return sitter.NewLanguage(python.Language())
	case "go":
		return sitter.NewLanguage(golang.Language())
	default:
		return nil
	}
}
func extract(ext, source string) (defs []definition, refs map[string]int, ok bool) {
	// A failing grammar/binding must skip this file, not unwind a session spawn.
	defer func() {
		if recover() != nil {
			defs = nil
			refs = nil
			ok = false
		}
	}()
	language := languageFor(ext)
	if language == nil || !utf8.ValidString(source) {
		return nil, nil, false
	}
	parser := sitter.NewParser()
	defer parser.Close()
	if e := parser.SetLanguage(language); e != nil {
		return nil, nil, false
	}
	src := []byte(source)
	tree := parser.Parse(src, nil)
	if tree == nil {
		return nil, nil, false
	}
	defer tree.Close()
	defs = make([]definition, 0)
	refs = make(map[string]int)
	lines := strings.Split(source, "\n")
	stack := []*sitter.Node{tree.RootNode()}
	visited := 0
	for len(stack) > 0 {
		node := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		visited++
		if visited > 200000 {
			break
		}
		kind := node.Kind()
		if defKinds[kind] {
			nameNode := node.ChildByFieldName("name")
			if nameNode == nil {
				nameNode = node.ChildByFieldName("type")
			}
			if nameNode == nil {
				for i := uint(0); i < node.NamedChildCount(); i++ {
					child := node.NamedChild(i)
					if child != nil && identKinds[child.Kind()] {
						nameNode = child
						break
					}
				}
			}
			if nameNode != nil {
				name := nameNode.Utf8Text(src)
				if strings.TrimSpace(name) != "" {
					line := int(nameNode.StartPosition().Row)
					signature := ""
					if line < len(lines) {
						signature = strings.TrimSpace(lines[line])
						if len(signature) > 120 {
							end := 120
							for end > 0 && !utf8.RuneStart(signature[end]) {
								end--
							}
							signature = signature[:end] + "…"
						}
					}
					defs = append(defs, definition{name: name, line: line, signature: signature})
				}
			}
		} else if identKinds[kind] {
			name := node.Utf8Text(src)
			if name != "" {
				refs[name]++
			}
		}
		// Source pushes children in natural order then pops from the end: preserve
		// reverse DFS, including stable tie ordering among definitions on one line.
		for i := uint(0); i < node.NamedChildCount(); i++ {
			if child := node.NamedChild(i); child != nil {
				stack = append(stack, child)
			}
		}
	}
	return defs, refs, true
}
