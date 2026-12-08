package producthttp

import (
	"otto/internal/improve"
	"testing"
)

func TestProductHTTPUsesExactCapturedImprovementPointer(t *testing.T) {
	t.Parallel()
	// This observer reports identity only; constructed engine/store/bus checks
	// are separately required by HTTP and watcher composition.
	first, foreign := new(improve.Engine), new(improve.Engine)
	h := &Handler{o: Options{Improvement: first}}
	if !h.UsesImprovement(first) || h.UsesImprovement(foreign) || h.UsesImprovement(nil) {
		t.Fatal("captured improvement identity")
	}
	var absent *Handler
	if absent.UsesImprovement(first) || (&Handler{}).UsesImprovement(first) {
		t.Fatal("absent binding admitted")
	}
}
