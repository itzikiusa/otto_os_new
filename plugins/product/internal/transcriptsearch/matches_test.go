package transcriptsearch

import (
	"strings"
	"testing"
)

func TestCountPreservesProductSearchSemantics(t *testing.T) {
	tests := []struct {
		name, text, needle string
		folded             bool
		cap, want          int
	}{
		{"case and title boundary", "A TITLE\nNeedle NEEDLE", "title\nneedle", false, 6, 1},
		{"stored untitled label", "Untitled transcript\nBody", "untitled", false, 2, 1},
		{"nonoverlapping", "AAAAAA", "aa", false, 5, 3},
		{"stop at remaining budget", "a  aa aaa", "a", false, 4, 4},
		{"miss", "Unrelated transcript", "needle", false, 1, 0},
		{"host folds contextual Greek sigma", "ος οσα οσ", "ος", true, 5, 1},
		{"host expands dotted capital I", "i\u0307 i", "i\u0307", true, 5, 1},
		{"literal combining mark and emoji", "e\u0301 é\n📚📚", "📚", true, 5, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Count(tt.text, tt.needle, tt.folded, tt.cap)
			if err != nil || got != tt.want {
				t.Fatalf("got %d, %v, want %d", got, err, tt.want)
			}
		})
	}
}

func TestCountRejectsInvalidFrames(t *testing.T) {
	cases := []struct {
		text, needle string
		folded       bool
		cap          int
	}{
		{"text", "", false, 4},
		{"text", strings.Repeat("a", 8193), false, 4},
		{"text", "text", false, 0},
		{"text", "text", false, 5001},
		{strings.Repeat("a", (1<<20)+1), "a", false, 4},
		{"ΟΣ", "ος", false, 4},
	}
	for index, tc := range cases {
		if _, err := Count(tc.text, tc.needle, tc.folded, tc.cap); err == nil {
			t.Errorf("invalid frame %d was accepted", index)
		}
	}
}
