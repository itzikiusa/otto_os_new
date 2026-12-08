package serdejson

import "testing"

func TestPrefixInheritedDepthUsesExistingContainerBoundary(t *testing.T) {
	for _, depth := range []int{0, 126} {
		_, _, e := DecodeFieldPrefixAtDepth([]byte(`[] trailing`), Field{Kind: Value}, depth)
		if e != nil {
			t.Fatal(depth, e)
		}
		_, e = VisitMapPrefixAtDepth([]byte(`{} trailing`), func(string) (Field, *Error) { return Field{Kind: Value}, nil }, depth)
		if e != nil {
			t.Fatal(depth, e)
		}
	}
	_, _, e := DecodeFieldPrefixAtDepth([]byte(`[]`), Field{Kind: Value}, 127)
	if e == nil || e.Category != Syntax || e.Message != "recursion limit exceeded" || e.Column != 1 {
		t.Fatal(e)
	}
	_, e = VisitMapPrefixAtDepth([]byte(`{}`), func(string) (Field, *Error) { return Field{Kind: Value}, nil }, 127)
	if e == nil || e.Category != Syntax || e.Message != "recursion limit exceeded" || e.Column != 1 {
		t.Fatal(e)
	}
	_, _, e = DecodeFieldPrefixAtDepth([]byte(`1`), Field{Kind: Value}, 127)
	if e != nil {
		t.Fatal("scalar at inherited depth", e)
	}
	for _, depth := range []int{-1, 128, int(^uint(0) >> 1)} {
		if _, _, e := DecodeFieldPrefixAtDepth([]byte(`1`), Field{Kind: Value}, depth); e == nil {
			t.Fatal("invalid depth", depth)
		}
		if _, e := VisitMapPrefixAtDepth([]byte(`{}`), func(string) (Field, *Error) { return Field{}, nil }, depth); e == nil {
			t.Fatal("invalid depth", depth)
		}
	}
}
