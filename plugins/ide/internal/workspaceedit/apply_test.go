package workspaceedit

import (
	"fmt"
	"strings"
	"testing"
)

func TestApply(t *testing.T) {
	tests := []struct {
		name, original, expected string
		edits                    []edit
		valid                    bool
	}{
		{"UTF-16 and mixed EOLs", "a🚀Old\r\nbOld\rcOld\n", "a🚀New\r\nbNew\rcNew\n",
			[]edit{{1, 4, 1, 7, "New"}, {2, 2, 2, 5, "New"}, {3, 2, 3, 5, "New"}}, true},
		{"mid surrogate", "a🚀b", "aXb", []edit{{1, 3, 1, 4, "X"}}, true},
		{"CRLF clamp", "🚀\r\n", "🚀X\r\nY", []edit{{2, 999, 99, 0, "Y"}, {1, 99, 1, 999, "X"}}, true},
		{"stable insertions beside replacement", "xy", "ABZYy",
			[]edit{{1, 1, 1, 2, "Z"}, {1, 1, 1, 1, "A"}, {0, 0, 1, 1, "B"}, {1, 2, 1, 2, "Y"}}, true},
		{"multiline range", "A\r\nB\rCD\n", "AXD\n", []edit{{1, 2, 3, 2, "X"}}, true},
		{"overlap", "abc", "", []edit{{1, 1, 1, 3, "X"}, {1, 2, 1, 2, "Y"}}, false},
		{"reversed", "abc", "", []edit{{1, 3, 1, 2, "X"}}, false},
		{"empty edit list", "abc", "", nil, false},
		{"empty result", "x", "", []edit{{1, 1, 1, 2, ""}}, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result, valid := apply(test.original, test.edits)
			if valid != test.valid || result != test.expected {
				t.Fatalf("got (%q, %t), want (%q, %t)", result, valid, test.expected, test.valid)
			}
		})
	}
}

func BenchmarkApply(b *testing.B) {
	for _, count := range []int{2, 600} {
		b.Run(fmt.Sprintf("%d-edits", count), func(b *testing.B) {
			content := strings.Repeat("let value = \"🚀\"; Old();\r\n", count*30)
			edits := make([]edit, count)
			for i := range edits {
				line := uint32((i + 1) * 30)
				edits[i] = edit{line, 19, line, 22, "New"}
			}
			b.ReportAllocs()
			b.SetBytes(int64(len(content)))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, valid := apply(content, edits); !valid {
					b.Fatal("fixture edits rejected")
				}
			}
		})
	}
}
