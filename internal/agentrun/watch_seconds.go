package agentrun

import "time"

// secondsDeadline counts full source u64 seconds without multiplying them into
// a Go Duration. Each watcher sample subtracts its bounded monotonic interval,
// retaining a fractional second exactly; the caller's scalar is snapshotted.
// This also avoids retaining a whole-uptime Duration that saturates at 290y.
type secondsDeadline struct {
	last    time.Time
	seconds uint64
	nanos   uint32
	done    bool
}

func newSecondsDeadline(start time.Time, seconds uint64) *secondsDeadline {
	return &secondsDeadline{last: start, seconds: seconds, done: seconds == 0}
}
func (d *secondsDeadline) expired(now time.Time) bool {
	if d.done {
		return true
	}
	elapsed := now.Sub(d.last)
	if elapsed <= 0 {
		return false
	}
	d.last = now
	seconds := uint64(elapsed / time.Second)
	nanos := uint32(elapsed % time.Second)
	if seconds > d.seconds || seconds == d.seconds && nanos >= d.nanos {
		d.seconds, d.nanos, d.done = 0, 0, true
		return true
	}
	d.seconds -= seconds
	if nanos > d.nanos {
		d.seconds--
		d.nanos = uint32(time.Second) + d.nanos - nanos
	} else {
		d.nanos -= nanos
	}
	return false
}
