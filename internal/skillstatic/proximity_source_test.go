package skillstatic

import (
	"strings"
	"testing"
)

// Original skill_review.rs static_proximity_handles_multibyte_window_edges;
// the static engine owns the shared implementation after extraction.
func TestSourceStaticProximityHandlesMultibyteWindowEdges(t *testing.T) {
	if containsNear("ignore"+strings.Repeat("€", 20)+"tail", []string{"ignore"}, []string{"system"}, 40) {
		t.Fatal("multibyte boundary produced a match")
	}
	if !containsNear("ignore é system", []string{"ignore"}, []string{"system"}, 40) {
		t.Fatal("nearby multibyte match lost")
	}
}
