package htmlsyntax

import (
	"context"
	"runtime"
	"strings"
	"testing"
)

func TestBrowserTreeBoundedAllocation(t *testing.T) {
	source := "<p>" + strings.Repeat("x", 2<<20) + "</p>"
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	doc, err := ParseDocument(context.Background(), source)
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatal(err)
	}
	allocated := after.TotalAlloc - before.TotalAlloc
	t.Logf("2MiB text parse: cumulative allocation=%d bytes; nodes=%d (not peak RSS)", allocated, len(doc.Created))
	// Regression budget only: not an input-size or accepted-depth restriction.
	if allocated > 64<<20 {
		t.Fatal("unexpected allocation amplification", allocated)
	}
	runtime.KeepAlive(doc)
}
