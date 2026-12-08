// Package insights implements the source global opt-in usage report service.
package insights

import (
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/insightsarchive"
	"time"
)

type Kind = insightsarchive.Kind

const (
	Day   = insightsarchive.Day
	Week  = insightsarchive.Week
	Month = insightsarchive.Month
)

var allKinds = [...]Kind{Day, Week, Month}

func FromPeriod(value string) (Kind, bool) { return insightsarchive.FromPeriod(value) }
func dayOf(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}
func validDate(t time.Time) bool {
	return t.Year() >= chronotime.MinYear && t.Year() <= chronotime.MaxYear
}
func checkedDays(d time.Time, n int) (time.Time, bool) {
	a := d.AddDate(0, 0, n)
	return a, validDate(a)
}
func fallbackDays(d time.Time, n int) time.Time {
	if a, ok := checkedDays(d, n); ok {
		return a
	}
	return d
}
func DuePeriod(k Kind, now time.Time) (time.Time, time.Time) {
	today := dayOf(now.UTC())
	switch k {
	case Day:
		d := fallbackDays(today, -1)
		return d, d
	case Week:
		m := fallbackDays(today, -((int(today.Weekday()) + 6) % 7))
		a := fallbackDays(m, -7)
		return a, fallbackDays(a, 6)
	case Month:
		first := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC)
		start := first.AddDate(0, -1, 0)
		if !validDate(start) {
			start = first
		}
		end, ok := checkedDays(first, -1)
		if !ok {
			end = start
		}
		return start, end
	}
	panic("invalid insights kind")
}
func RequestedPeriod(k Kind, offset int64, today time.Time) (time.Time, time.Time, bool) {
	today = dayOf(today)
	if offset < 0 {
		return time.Time{}, time.Time{}, false
	}
	const maxDays = int64(chronotime.MaxYear-chronotime.MinYear+1) * 366
	switch k {
	case Day:
		if offset > maxDays {
			return time.Time{}, time.Time{}, false
		}
		a, ok := checkedDays(today, -int(offset))
		return a, a, ok
	case Week:
		if offset > maxDays/7 {
			return time.Time{}, time.Time{}, false
		}
		m, ok := checkedDays(today, -((int(today.Weekday()) + 6) % 7))
		if !ok {
			return time.Time{}, time.Time{}, false
		}
		a, ok := checkedDays(m, -int(offset*7))
		if !ok {
			return time.Time{}, time.Time{}, false
		}
		b, ok := checkedDays(a, 6)
		return a, b, ok
	case Month:
		if offset > int64(^uint32(0)) {
			return time.Time{}, time.Time{}, false
		}
		first := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC)
		a := first.AddDate(0, -int(offset), 0)
		next := a.AddDate(0, 1, 0)
		if !validDate(a) || !validDate(next) {
			return time.Time{}, time.Time{}, false
		}
		b, ok := checkedDays(next, -1)
		return a, b, ok
	}
	return time.Time{}, time.Time{}, false
}
func ymd(d time.Time) string {
	y := fmt.Sprintf("%04d", d.Year())
	if d.Year() < 0 {
		y = fmt.Sprintf("-%04d", -d.Year())
	} else if d.Year() > 9999 {
		y = "+" + y
	}
	return fmt.Sprintf("%s%02d%02d", y, d.Month(), d.Day())
}
func PeriodKey(k Kind, a, b time.Time) string { return k.Word() + ":" + ymd(a) + "_" + ymd(b) }
