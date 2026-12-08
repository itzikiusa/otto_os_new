package channels

import (
	"testing"
	"time"
)

// Source owns one tokio::Interval for the tailer's entire lifetime. Parking
// selects a separate idle sleep; a short turn flip never resets that interval.
// begin_turn also does not call status_ticker.reset(). A resumed turn before
// the existing next deadline therefore cannot invent another immediate tick.
func TestIndependentMirrorShortTurnResumeKeepsSourceStatusDeadline(t *testing.T) {
	clock := newMirrorStatusClock(true, 2*time.Second, 10*time.Second)
	defer clock.close()
	select {
	case <-clock.channel(true):
	case <-time.After(time.Second):
		t.Fatal("source initial immediate tick missing")
	}
	clock.consume(true)
	clock.channel(false)
	select {
	case <-clock.channel(true):
		t.Fatal("short turn resume reset the existing status interval to an immediate tick")
	case <-time.After(50 * time.Millisecond):
	}
}
