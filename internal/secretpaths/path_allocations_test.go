package secretpaths

import (
	"reflect"
	"strings"
	"testing"
)

// Frozen pre-optimization parser: preserve its Rust Path::components semantics,
// not filepath.Clean semantics (which would consume literal ParentDir).
func frozenComponentsForAllocationParity(path string) []string {
	var out []string
	if strings.HasPrefix(path, "/") {
		out = append(out, "/")
	}
	for i, part := range strings.Split(path, "/") {
		if part == "" {
			continue
		}
		if part == "." {
			if i == 0 && len(out) == 0 {
				out = append(out, ".")
			}
			continue
		}
		out = append(out, part)
	}
	return out
}
func frozenPrefixForAllocationParity(path, prefix string) bool {
	p, q := frozenComponentsForAllocationParity(path), frozenComponentsForAllocationParity(prefix)
	if len(q) > len(p) {
		return false
	}
	for i := range q {
		if p[i] != q[i] {
			return false
		}
	}
	return true
}
func TestPathComponentLiteralRulesBeforeAllocationOptimization(t *testing.T) {
	cases := []struct {
		path string
		want []string
	}{
		{"", nil}, {"/", []string{"/"}}, {"///", []string{"/"}},
		{".", []string{"."}}, {"././", []string{"."}}, {".//a/./b", []string{".", "a", "b"}},
		{"//./a///b/", []string{"/", "a", "b"}}, {"a/../b", []string{"a", "..", "b"}},
		{"/a/../../b", []string{"/", "a", "..", "..", "b"}}, {".././a", []string{"..", "a"}},
		{"a\\b/./c", []string{"a\\b", "c"}}, {"雪/../x", []string{"雪", "..", "x"}},
		{"a\x00b/./x", []string{"a\x00b", "x"}}, {"a\xffb/../x", []string{"a\xffb", "..", "x"}},
		{"/System//Volumes/./Data/../x", []string{"/", "System", "Volumes", "Data", "..", "x"}},
	}
	for _, c := range cases {
		if got := components(c.path); !reflect.DeepEqual(got, c.want) {
			t.Fatalf("components(%q)=%q want %q", c.path, got, c.want)
		}
	}
}
func TestPathComparisonFrozenParserEquivalence(t *testing.T) {
	parts := []string{"", ".", "..", "a", "a.b", "雪", "a\xffb", "a\x00b"}
	paths := []string{"", "/", "//", "./", "/System/Volumes/Data", "/System/Volumes/Database"}
	for _, a := range parts {
		for _, b := range parts {
			for _, c := range parts {
				relative := a + "/" + b + "/" + c
				paths = append(paths, relative, "/"+relative, "//./"+relative, "./"+relative)
			}
		}
	}
	for _, path := range paths {
		if got, want := components(path), frozenComponentsForAllocationParity(path); !reflect.DeepEqual(got, want) {
			t.Fatalf("component drift path=%q got=%q want=%q", path, got, want)
		}
		for _, prefix := range []string{"", "/", ".", "..", "/System/Volumes/Data", "a", path, strings.TrimSuffix(path, "/"), path + "/child", path + "x"} {
			if got, want := hasPrefix(path, prefix), frozenPrefixForAllocationParity(path, prefix); got != want {
				t.Fatalf("prefix drift path=%q prefix=%q got=%v want=%v", path, prefix, got, want)
			}
			want := frozenPrefixForAllocationParity(path, prefix) && frozenPrefixForAllocationParity(prefix, path)
			if got := pathEqual(path, prefix); got != want {
				t.Fatalf("equality drift path=%q prefix=%q got=%v want=%v", path, prefix, got, want)
			}
		}
	}
}

var allocationComparisonSink bool
var allocationComponentsSink []string

func TestPathComparisonsDoNotMaterializeComponents(t *testing.T) {
	pairs := [][2]string{
		{"/System//Volumes/./Data/Users/person/.ssh/config", "/System/Volumes/Data/Users/person/.ssh"},
		{"./notes/../outside", "notes"}, {"/etcetera/file", "/etc"}, {"///etc//./hosts", "/etc"},
	}
	for _, pair := range pairs {
		prefixAllocs := testing.AllocsPerRun(100, func() { allocationComparisonSink = hasPrefix(pair[0], pair[1]) })
		if prefixAllocs != 0 {
			t.Errorf("prefix comparison path=%q allocates %.0f objects; comparison must not materialize component slices", pair[0], prefixAllocs)
		}
		equalAllocs := testing.AllocsPerRun(100, func() { allocationComparisonSink = pathEqual(pair[0], pair[1]) })
		if equalAllocs != 0 {
			t.Errorf("equality comparison path=%q allocates %.0f objects; comparison must not materialize component slices", pair[0], equalAllocs)
		}
	}
}
func TestPathComponentsMaterializationAllocatesOnlyItsResult(t *testing.T) {
	path := "/System//Volumes/./Data/Users/person/workspace/../project/src/file.go"
	allocations := testing.AllocsPerRun(100, func() { allocationComponentsSink = components(path) })
	if allocations > 1 {
		t.Fatalf("component materialization allocates %.0f objects; only the requested result slice may allocate", allocations)
	}
}
