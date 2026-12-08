package chronotime

import (
	"errors"
	"math"
	"time"
)

var ErrDurationRange = errors.New("chrono duration out of range")
var ErrGoDurationRange = errors.New("chrono duration cannot be represented by time.Duration")

// Delta uses chrono's floor-second + nonnegative-nanosecond representation;
// its range is exactly +/- math.MaxInt64 milliseconds.
type Delta struct {
	seconds int64
	nanos   int32
}

const maxDeltaSeconds = math.MaxInt64 / 1000
const maxDeltaNanos = (math.MaxInt64 % 1000) * 1000000
const minDeltaSeconds = -maxDeltaSeconds - 1
const minDeltaNanos = nanosPerSecond - maxDeltaNanos

func NewDelta(seconds int64, nanos uint32) (Delta, error) {
	if nanos >= nanosPerSecond || seconds < minDeltaSeconds || seconds > maxDeltaSeconds || seconds == maxDeltaSeconds && nanos > maxDeltaNanos || seconds == minDeltaSeconds && nanos < minDeltaNanos {
		return Delta{}, ErrDurationRange
	}
	return Delta{seconds, int32(nanos)}, nil
}
func DeltaSeconds(seconds int64) (Delta, error) { return NewDelta(seconds, 0) }
func DeltaDays(days int64) (Delta, error) {
	if days > maxDeltaSeconds/86400 || days < minDeltaSeconds/86400 {
		return Delta{}, ErrDurationRange
	}
	return NewDelta(days*86400, 0)
}
func DeltaFromDuration(d time.Duration) Delta {
	seconds := int64(d) / nanosPerSecond
	fraction := int64(d) % nanosPerSecond
	if fraction < 0 {
		fraction += nanosPerSecond
		seconds--
	}
	return Delta{seconds, int32(fraction)}
}
func (d Delta) NumSeconds() int64 {
	if d.seconds < 0 && d.nanos > 0 {
		return d.seconds + 1
	}
	return d.seconds
}
func (d Delta) SubsecNanos() int32 {
	if d.seconds < 0 && d.nanos > 0 {
		return d.nanos - nanosPerSecond
	}
	return d.nanos
}
func (d Delta) Neg() Delta {
	if d.nanos == 0 {
		return Delta{-d.seconds, 0}
	}
	return Delta{-d.seconds - 1, nanosPerSecond - d.nanos}
}
func (d Delta) ToDuration() (time.Duration, error) {
	seconds := d.NumSeconds()
	fraction := int64(d.SubsecNanos())
	if seconds > math.MaxInt64/nanosPerSecond || seconds < math.MinInt64/nanosPerSecond || seconds == math.MaxInt64/nanosPerSecond && fraction > math.MaxInt64%nanosPerSecond || seconds == math.MinInt64/nanosPerSecond && fraction < math.MinInt64%nanosPerSecond {
		return 0, ErrGoDurationRange
	}
	return time.Duration(seconds*nanosPerSecond + fraction), nil
}
