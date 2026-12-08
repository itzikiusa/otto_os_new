package product

import (
	"context"
	"math"
	"testing"
	"time"
)

func TestWatcherSourceCadenceFloorBoundaryAndLargeDuration(t *testing.T) {
	start := time.Unix(0, 0)
	for _, minutes := range []int64{math.MinInt64, -1, 0, 1, 5} {
		if !watchStoryDue(minutes, start, false, start) {
			t.Fatal("never polled not due", minutes)
		}
		if watchStoryDue(minutes, start, true, start.Add(5*time.Minute-time.Nanosecond)) {
			t.Fatal("before source floor admitted", minutes)
		}
		if !watchStoryDue(minutes, start, true, start.Add(5*time.Minute)) {
			t.Fatal("source exact floor refused", minutes)
		}
	}
	if watchStoryDue(60, start, true, start.Add(59*time.Minute)) {
		t.Fatal("cadence shortened")
	}
	if !watchStoryDue(60, start, true, start.Add(time.Hour)) {
		t.Fatal("cadence boundary missed")
	}
	if watchStoryDue(math.MaxInt64, start, true, start.Add(24*time.Hour)) {
		t.Fatal("Go duration overflow shortened source cadence")
	}
}
func TestWatcherFailedScanSleepsSourceIntervalAndRetainsClose(t *testing.T) {
	w, o := privateWatcherFixture(t)
	clock := &stepWatchClock{time.Unix(0, 0), make(chan time.Duration, 4), make(chan struct{})}
	w.clock = clock
	if e := o.Store.Reader.Close(); e != nil {
		t.Fatal(e)
	}
	if e := w.Start(context.Background()); e != nil {
		t.Fatal(e)
	}
	select {
	case d := <-clock.sleeps:
		if d != 60*time.Second {
			t.Fatal(d)
		}
	case <-time.After(time.Second):
		t.Fatal("failed scan did not back off")
	}
	if e := w.Close(context.Background()); e != nil || !w.ShutdownComplete() {
		t.Fatal(e)
	}
}
