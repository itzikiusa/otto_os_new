//go:build darwin && cgo && !otto_no_fsevents

package gitservice

import (
	"testing"
	"time"
)

func TestLargeTreeMetricArithmeticUsesOneCoreAndClampsObserverOverhead(t *testing.T) {
	if got := oneCorePercent(100*time.Millisecond, 2*time.Second); got != 5 {
		t.Fatal(got)
	}
	if got := measuredChildCPU(10*time.Millisecond, 20*time.Millisecond); got != 0 {
		t.Fatal(got)
	}
	if got := measuredChildCPU(30*time.Millisecond, 20*time.Millisecond); got != 10*time.Millisecond {
		t.Fatal(got)
	}
}
