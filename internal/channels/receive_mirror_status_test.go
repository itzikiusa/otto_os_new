package channels

import (
	"testing"
	"time"
)

func TestSourceMirrorStatusWakesParkBetweenTurns(t *testing.T) {
	tick, probe := 20*time.Millisecond, 150*time.Millisecond
	c := newMirrorStatusClock(false, tick, probe)
	defer c.close()
	start := time.Now()
	headers, wakes := 0, 0
	for time.Since(start) < 3*probe {
		<-c.channel(false)
		wakes++
		if !c.consume(false) {
			headers++
		}
	}
	if headers != 0 || wakes != 3 {
		t.Fatal(headers, wakes)
	}
	start = time.Now()
	live := 0
	for time.Since(start) < 10*tick {
		<-c.channel(true)
		if !c.consume(true) {
			live++
		}
	}
	if live < 8 {
		t.Fatal(live)
	}
}

func TestMirrorStatusBeginTurnDoesNotResetExistingPhase(t *testing.T) {
	c := newMirrorStatusClock(true, 2*time.Second, 10*time.Second)
	defer c.close()
	<-c.channel(true)
	c.consume(true)
	c.restart()
	select {
	case <-c.channel(true):
		t.Fatal("begin_turn reset interval phase")
	case <-time.After(50 * time.Millisecond):
	}
}
func TestMirrorSourceSkipDeadlineAndLateGrace(t *testing.T) {
	start := time.Now()
	period := 20 * time.Millisecond
	for _, tc := range []struct{ late, want time.Duration }{{0, 20 * time.Millisecond}, {5 * time.Millisecond, 20 * time.Millisecond}, {6 * time.Millisecond, 20 * time.Millisecond}, {45 * time.Millisecond, 60 * time.Millisecond}, {65 * time.Millisecond, 80 * time.Millisecond}} {
		got := mirrorNextStatusDeadline(start, start.Add(tc.late), period)
		if !got.Equal(start.Add(tc.want)) {
			t.Fatal(tc, got.Sub(start))
		}
	}
}
