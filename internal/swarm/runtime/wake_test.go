package runtime

import (
	"context"
	"otto/internal/events"
	"testing"
	"time"
)

func TestBellsRetainOnePermitRefcountAndWaitCancellation(t *testing.T) {
	bus, _ := events.NewBus(4)
	defer bus.Close()
	r, e := NewWakeRegistry(context.Background(), bus)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	r.Poke("absent")
	if r.HasBell("absent") {
		t.Fatal("poke allocated")
	}
	old, e := r.Register("s")
	if e != nil {
		t.Fatal(e)
	}
	next, e := r.Register("s")
	if e != nil {
		t.Fatal(e)
	}
	old.Close()
	if !r.HasBell("s") {
		t.Fatal("overlapping restart lost bell")
	}
	for i := 0; i < 50; i++ {
		r.Poke("s")
	}
	start := time.Now()
	if next.Wait(context.Background(), time.Now()) {
		t.Fatal("stopped")
	}
	if time.Since(start) < MinGap-50*time.Millisecond {
		t.Fatal("gap bypassed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if !next.Wait(ctx, time.Now().Add(-2*MinGap)) {
		t.Fatal("burst retained additional permit")
	}
	next.Close()
	next.Close()
	if r.HasBell("s") {
		t.Fatal("last guard leaked")
	}
}
func TestActualBusListenerFiltersAndJoins(t *testing.T) {
	bus, _ := events.NewBus(4)
	defer bus.Close()
	r, e := NewWakeRegistry(context.Background(), bus)
	if e != nil {
		t.Fatal(e)
	}
	bell, e := r.Register("s")
	if e != nil {
		t.Fatal(e)
	}
	defer bell.Close()
	if e = r.EnsureListener(); e != nil {
		t.Fatal(e)
	}
	if e = r.EnsureListener(); e != nil {
		t.Fatal(e)
	}
	if _, e = bus.Publish(&events.SwarmStatus{SwarmID: "s", Status: "active"}); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if bell.Wait(ctx, time.Now().Add(-2*MinGap)) {
		t.Fatal("actual event did not ring")
	}
	for _, event := range []events.Event{&events.SwarmTaskUpdated{SwarmID: "s"}, &events.SwarmRunUpdated{SwarmID: "s"}, &events.SwarmGoalUpdated{SwarmID: "s"}, &events.SwarmProjectCleared{SwarmID: "s"}} {
		if id, ok := swarmOf(event); !ok || id != "s" {
			t.Fatal(event)
		}
	}
	if _, ok := swarmOf(&events.UsageMetricsTick{}); ok {
		t.Fatal("unrelated event")
	}
	done := make(chan bool, 1)
	go func() { done <- bell.Wait(context.Background(), time.Now()) }()
	r.Close()
	r.Close()
	select {
	case stopped := <-done:
		if !stopped {
			t.Fatal("registry close did not cancel wait")
		}
	case <-time.After(time.Second):
		t.Fatal("orphan wait")
	}
	if _, e = r.Register("closed"); e == nil {
		t.Fatal("accepted after close")
	}
}
