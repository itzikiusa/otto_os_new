// Package chronotime preserves chrono 0.4.45's UTC timestamp and leap-second
// identity. It is not a complete replacement for chrono's timezone/calendar API.
// Arithmetic is adapted from chrono under the MIT license in LICENSE.
package chronotime

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const MinYear = -262143
const MaxYear = 262142
const nanosPerSecond = 1000000000

var ErrRange = errors.New("chrono timestamp out of range")
var ErrLeapConversion = errors.New("leap second cannot be represented by time.Time")
var ErrSyntax = errors.New("invalid chrono timestamp")

// Time stores the UTC Unix second and the source's subsecond, which can reach
// 1,999,999,999 on second59. The zero value is the Unix epoch, as in chrono.
type Time struct {
	seconds int64
	nanos   uint32
}

func FromUnix(seconds int64, nanos uint32) (Time, error) {
	if nanos >= 2*nanosPerSecond || nanos >= nanosPerSecond && mod(seconds, 60) != 59 {
		return Time{}, ErrRange
	}
	y := time.Unix(seconds, 0).UTC().Year()
	if y < MinYear || y > MaxYear {
		return Time{}, ErrRange
	}
	return Time{seconds, nanos}, nil
}
func FromTime(v time.Time) (Time, error) { return FromUnix(v.Unix(), uint32(v.Nanosecond())) }
func Now() Time                          { v, _ := FromTime(time.Now()); return v }

// ToTime refuses to silently normalize a leap timestamp into the next second.
func (t Time) ToTime() (time.Time, error) {
	if t.LeapSecond() {
		return time.Time{}, ErrLeapConversion
	}
	return time.Unix(t.seconds, int64(t.nanos)).UTC(), nil
}
func (t Time) Unix() int64        { return t.seconds }
func (t Time) Nanosecond() uint32 { return t.nanos }
func (t Time) LeapSecond() bool   { return t.nanos >= nanosPerSecond }
func (t Time) Compare(other Time) int {
	if t.seconds < other.seconds {
		return -1
	}
	if t.seconds > other.seconds {
		return 1
	}
	if t.nanos < other.nanos {
		return -1
	}
	if t.nanos > other.nanos {
		return 1
	}
	return 0
}
func (t Time) Before(other Time) bool { return t.Compare(other) < 0 }
func (t Time) After(other Time) bool  { return t.Compare(other) > 0 }
func (t Time) Equal(other Time) bool  { return t == other }
func (t Time) format(z bool) string {
	v := time.Unix(t.seconds, 0).UTC()
	year := v.Year()
	yearText := fmt.Sprintf("%04d", year)
	if year < 0 || year > 9999 {
		yearText = fmt.Sprintf("%+05d", year)
	}
	second := v.Second()
	fraction := t.nanos
	if fraction >= nanosPerSecond {
		second++
		fraction -= nanosPerSecond
	}
	out := fmt.Sprintf("%s-%02d-%02dT%02d:%02d:%02d", yearText, int(v.Month()), v.Day(), v.Hour(), v.Minute(), second)
	if fraction != 0 {
		switch {
		case fraction%1000000 == 0:
			out += fmt.Sprintf(".%03d", fraction/1000000)
		case fraction%1000 == 0:
			out += fmt.Sprintf(".%06d", fraction/1000)
		default:
			out += fmt.Sprintf(".%09d", fraction)
		}
	}
	if z {
		return out + "Z"
	}
	return out + "+00:00"
}

// RFC3339 matches DateTime<Utc>::to_rfc3339(), including AutoSi precision.
func (t Time) RFC3339() string              { return t.format(false) }
func (t Time) String() string               { return t.RFC3339() }
func (t Time) MarshalJSON() ([]byte, error) { return json.Marshal(t.format(true)) }
func (t *Time) UnmarshalJSON(b []byte) error {
	if len(b) == 0 || b[0] != '"' {
		return ErrSyntax
	}
	var s string
	if e := json.Unmarshal(b, &s); e != nil {
		return e
	}
	v, e := parseRelaxed(s)
	if e != nil {
		return e
	}
	*t = v
	return nil
}
func (t Time) MarshalText() ([]byte, error) { return []byte(t.format(true)), nil }
func (t *Time) UnmarshalText(b []byte) error {
	v, e := parseRelaxed(string(b))
	if e != nil {
		return e
	}
	*t = v
	return nil
}
func mod(a, b int64) int64 {
	r := a % b
	if r < 0 {
		r += b
	}
	return r
}

// CheckedAdd follows chrono's only-known-leap assumption. Adding a whole day
// to a leap timestamp removes leap identity, matching chrono's doctests.
func (t Time) CheckedAdd(d Delta) (Time, error) {
	seconds := t.seconds
	fraction := int64(t.nanos)
	addSeconds := d.NumSeconds()
	addFraction := int64(d.SubsecNanos())
	if fraction >= nanosPerSecond {
		switch {
		case addSeconds > 0 || addFraction > 0 && fraction >= 2*nanosPerSecond-addFraction:
			fraction -= nanosPerSecond
		case addSeconds < 0:
			fraction -= nanosPerSecond
			seconds++
		default:
			return FromUnix(seconds, uint32(fraction+addFraction))
		}
	}
	seconds += addSeconds
	fraction += addFraction
	if fraction < 0 {
		fraction += nanosPerSecond
		seconds--
	} else if fraction >= nanosPerSecond {
		fraction -= nanosPerSecond
		seconds++
	}
	return FromUnix(seconds, uint32(fraction))
}

// Sub matches chrono's separate date and time-of-day subtraction. This matters
// across midnight: duration equality does not imply timestamp identity.
func (t Time) Sub(other Time) Delta {
	seconds := t.seconds - other.seconds
	left, right := mod(t.seconds, 86400), mod(other.seconds, 86400)
	if left > right && other.LeapSecond() {
		seconds++
	} else if left < right && t.LeapSecond() {
		seconds--
	}
	fraction := int64(t.nanos) - int64(other.nanos)
	seconds += fraction / nanosPerSecond
	fraction %= nanosPerSecond
	if fraction < 0 {
		fraction += nanosPerSecond
		seconds--
	}
	return Delta{seconds, int32(fraction)}
}
