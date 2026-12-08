package channels

import "time"

// mirrorStatusClock keeps one source Interval deadline for the entire tailer.
// An idle future has its own probe delay; creating it never changes the active
// interval's phase. There is no background periodic wake while parked.
type mirrorStatusClock struct {
	timer       *time.Timer
	next        time.Time
	tick, probe time.Duration
}

func newMirrorStatusClock(live bool, tick, probe time.Duration) *mirrorStatusClock {
	now := time.Now()
	delay := probe
	if live {
		delay = 0
	}
	return &mirrorStatusClock{timer: time.NewTimer(delay), next: now, tick: tick, probe: probe}
}
func (c *mirrorStatusClock) reset(delay time.Duration) {
	if !c.timer.Stop() {
		select {
		case <-c.timer.C:
		default:
		}
	}
	c.timer.Reset(delay)
}
func (c *mirrorStatusClock) channel(live bool) <-chan time.Time {
	if live {
		c.reset(time.Until(c.next))
	} else {
		c.reset(c.probe)
	}
	return c.timer.C
}

// Pinned Tokio 1.53.1 Interval::poll_tick tolerates 5ms lateness; only after
// that does MissedTickBehavior::Skip advance to the next original phase slot.
func mirrorNextStatusDeadline(scheduled, now time.Time, period time.Duration) time.Time {
	late := now.Sub(scheduled)
	if late > 5*time.Millisecond {
		return now.Add(period - late%period)
	}
	return scheduled.Add(period)
}
func (c *mirrorStatusClock) consume(live bool) bool {
	if live {
		c.next = mirrorNextStatusDeadline(c.next, time.Now(), c.tick)
	}
	c.channel(live)
	return !live
}

// Source begin_turn resets the feed/watchdog, not status_ticker. Re-arm its
// existing deadline, which may already be due after a long idle interval.
func (c *mirrorStatusClock) restart() { c.channel(true) }
func (c *mirrorStatusClock) close()   { c.timer.Stop() }
