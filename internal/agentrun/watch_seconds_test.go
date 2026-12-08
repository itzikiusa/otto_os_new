package agentrun

import (
	"math"
	"testing"
	"time"
)

func TestWatchWideSecondsNeverWrapsAtDurationBoundary(t *testing.T) {
	start := time.Now()
	seconds := uint64(10_000_000_000)
	d := newSecondsDeadline(start, seconds)
	step := time.Duration(2_000_000_000) * time.Second
	at := start
	for range 4 {
		at = at.Add(step)
		if d.expired(at) {
			t.Fatal("317-year source budget expired early")
		}
	}
	at = at.Add(step - time.Nanosecond)
	if d.expired(at) {
		t.Fatal("nanosecond boundary")
	}
	if !d.expired(at.Add(time.Nanosecond)) {
		t.Fatal("full source budget never expires")
	}
	max := newSecondsDeadline(start, math.MaxUint64)
	if max.expired(start.Add(step)) || max.seconds != math.MaxUint64-2_000_000_000 {
		t.Fatal(max)
	}
	if !newSecondsDeadline(start, 0).expired(start) {
		t.Fatal("zero timeout")
	}
}
func TestWatchWideSecondsCarriesFractionAndIgnoresBackwardSample(t *testing.T) {
	start := time.Now()
	d := newSecondsDeadline(start, 2)
	if d.expired(start.Add(750*time.Millisecond)) || d.seconds != 1 || d.nanos != 250_000_000 {
		t.Fatal(d)
	}
	if d.expired(start.Add(500*time.Millisecond)) || d.seconds != 1 || d.nanos != 250_000_000 {
		t.Fatal("backward sample changed monotonic budget", d)
	}
	if d.expired(start.Add(time.Second)) || d.seconds != 1 || d.nanos != 0 {
		t.Fatal(d)
	}
	if d.expired(start.Add(2*time.Second - time.Nanosecond)) {
		t.Fatal("early")
	}
	if !d.expired(start.Add(2 * time.Second)) {
		t.Fatal("late")
	}
}
func TestWatchSecondsIsAdditiveAndCallerValueIsSnapshot(t *testing.T) {
	var req WatchRequest
	if req.TimeoutSeconds != nil {
		t.Fatal("default changed")
	}
	n := uint64(math.MaxUint64)
	req.TimeoutSeconds = &n
	d := newSecondsDeadline(time.Now(), *req.TimeoutSeconds)
	n = 0
	if d.seconds != math.MaxUint64 {
		t.Fatal("captured caller scalar not owned")
	}
}
