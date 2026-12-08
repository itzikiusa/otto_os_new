// Package native exposes only the tree-sitter API used by repository maps.
// Grammar packages supply opaque language pointers; this package owns the only
// runtime core linked into the daemon. Upstream files retain their MIT license.
package native

/*
#cgo CFLAGS: -std=c11 -D_POSIX_C_SOURCE=200112L -D_DEFAULT_SOURCE -D_BSD_SOURCE -D_DARWIN_C_SOURCE -I${SRCDIR}/tree-sitter/include -I${SRCDIR}/tree-sitter/src
#include <tree_sitter/api.h>
#include <stdlib.h>
*/
import "C"

import (
	"errors"
	"unsafe"
)

// CoreVersion is backed by the checksum-pinned C sources verified in tests.
func CoreVersion() string { return "0.27.1" }

type Language struct{ ptr *C.TSLanguage }

func NewLanguage(pointer unsafe.Pointer) *Language { return &Language{ptr: (*C.TSLanguage)(pointer)} }

type Parser struct{ ptr *C.TSParser }

func NewParser() *Parser { return &Parser{ptr: C.ts_parser_new()} }
func (parser *Parser) Close() {
	if parser != nil && parser.ptr != nil {
		C.ts_parser_delete(parser.ptr)
		parser.ptr = nil
	}
}
func (parser *Parser) SetLanguage(language *Language) error {
	if parser == nil || parser.ptr == nil || language == nil || language.ptr == nil {
		return errors.New("tree-sitter: missing parser or language")
	}
	if !bool(C.ts_parser_set_language(parser.ptr, language.ptr)) {
		return errors.New("tree-sitter: incompatible language ABI")
	}
	return nil
}
func (parser *Parser) Parse(source []byte, old *Tree) *Tree {
	if parser == nil || parser.ptr == nil || uint64(len(source)) > uint64(^uint32(0)) {
		return nil
	}
	// C owns this copy for the entire synchronous parse; no Go pointer is retained.
	input := C.CBytes(source)
	defer C.free(input)
	var previous *C.TSTree
	if old != nil {
		previous = old.ptr
	}
	tree := C.ts_parser_parse_string(parser.ptr, previous, (*C.char)(input), C.uint32_t(len(source)))
	if tree == nil {
		return nil
	}
	return &Tree{ptr: tree}
}

type Tree struct{ ptr *C.TSTree }

func (tree *Tree) Close() {
	if tree != nil && tree.ptr != nil {
		C.ts_tree_delete(tree.ptr)
		tree.ptr = nil
	}
}
func (tree *Tree) RootNode() *Node {
	if tree == nil || tree.ptr == nil {
		return nil
	}
	return node(C.ts_tree_root_node(tree.ptr))
}

type Node struct{ value C.TSNode }
type Point struct{ Row, Column uint }

func node(value C.TSNode) *Node {
	if bool(C.ts_node_is_null(value)) {
		return nil
	}
	return &Node{value: value}
}
func (n *Node) Kind() string          { return C.GoString(C.ts_node_type(n.value)) }
func (n *Node) NamedChildCount() uint { return uint(C.ts_node_named_child_count(n.value)) }
func (n *Node) NamedChild(index uint) *Node {
	if uint64(index) > uint64(^uint32(0)) {
		return nil
	}
	return node(C.ts_node_named_child(n.value, C.uint32_t(index)))
}
func (n *Node) ChildByFieldName(name string) *Node {
	if uint64(len(name)) > uint64(^uint32(0)) {
		return nil
	}
	field := C.CString(name)
	defer C.free(unsafe.Pointer(field))
	return node(C.ts_node_child_by_field_name(n.value, field, C.uint32_t(len(name))))
}
func (n *Node) Utf8Text(source []byte) string {
	start, end := uint64(C.ts_node_start_byte(n.value)), uint64(C.ts_node_end_byte(n.value))
	if start > end || end > uint64(len(source)) {
		return ""
	}
	return string(source[start:end])
}
func (n *Node) StartPosition() Point {
	point := C.ts_node_start_point(n.value)
	return Point{Row: uint(point.row), Column: uint(point.column)}
}
func (n *Node) HasError() bool { return bool(C.ts_node_has_error(n.value)) }
func (n *Node) ToSexp() string {
	value := C.ts_node_string(n.value)
	if value == nil {
		return ""
	}
	defer C.free(unsafe.Pointer(value))
	return C.GoString(value)
}
