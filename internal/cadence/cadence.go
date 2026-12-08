package cadence

import (
	"encoding/json"
	"fmt"
	"math"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"strconv"
	"strings"
	"time"
)

const MinIntervalMin int64 = 5
const MaxIntervalMin int64 = 525600

func IsDue(spec json.RawMessage, last *Instant, now Instant, z *time.Location) bool {
	return IsDueSince(spec, last, nil, now, z)
}
func IsDueSince(spec json.RawMessage, last, created *Instant, now Instant, z *time.Location) bool {
	h, m := at(spec)
	switch cadence(spec) {
	case "interval":
		return last == nil || now.Sub(*last).NumSeconds()/60 >= everyMin(spec)
	case "daily":
		var slot *Instant
		if last == nil {
			slot = scheduledOn(day(now, z), z, h, m)
		} else {
			slot = nextDaily(*last, z, h, m)
		}
		return slot != nil && !now.Before(*slot)
	case "weekly":
		wd := weekday(spec, true)
		var slot *Instant
		if last != nil {
			slot = nextWeekly(*last, z, h, m, wd)
		} else {
			if monday(day(now, z)) != wd {
				return false
			}
			slot = scheduledOn(day(now, z), z, h, m)
		}
		return slot != nil && !now.Before(*slot)
	case "cron":
		s, e := ParseCron(stringField(fields(spec), "expr", ""))
		if e != nil {
			return false
		}
		anchor := cronAnchor(last, created, now)
		if anchor == nil {
			return false
		}
		next := s.NextAfter(*anchor, z)
		return next != nil && !next.After(now)
	case "once":
		slot := OnceAt(spec, z)
		return last == nil && slot != nil && !now.Before(*slot)
	}
	return false
}
func EffectiveCursor(spec json.RawMessage, last, armed *Instant) *Instant {
	if cadence(spec) == "once" || (cadence(spec) == "cron" && last == nil) {
		return copyInstant(last)
	}
	if last != nil && armed != nil {
		v := later(*last, *armed)
		return &v
	}
	if last != nil {
		return copyInstant(last)
	}
	return copyInstant(armed)
}
func cronAnchor(cursor, created *Instant, now Instant) *Instant {
	if cursor != nil {
		return copyInstant(cursor)
	}
	if created != nil {
		floor := addDays(now, -7)
		if floor == nil {
			return nil
		}
		v := later(*created, *floor)
		return &v
	}
	return addMinutes(now, -1)
}
func ServedOccurrence(spec json.RawMessage, cursor, created *Instant, now Instant, z *time.Location) Instant {
	h, m := at(spec)
	var due *Instant
	switch cadence(spec) {
	case "interval":
		if cursor != nil {
			every := everyMin(spec)
			steps := now.Sub(*cursor).NumSeconds() / 60 / every
			if steps >= 1 && steps <= math.MaxInt64/every {
				due = addMinutes(*cursor, steps*every)
				if due != nil && due.After(now) {
					due = nil
				}
			}
		}
	case "daily":
		if cursor != nil {
			due = latestDaily(now, z, h, m)
			if due != nil && !cursor.Before(*due) {
				due = nil
			}
		} else {
			due = scheduledOn(day(now, z), z, h, m)
			if due != nil && due.After(now) {
				due = nil
			}
		}
	case "weekly":
		if cursor != nil {
			due = latestWeekly(now, z, h, m, weekday(spec, true))
			if due != nil && !cursor.Before(*due) {
				due = nil
			}
		} else {
			due = scheduledOn(day(now, z), z, h, m)
			if due != nil && due.After(now) {
				due = nil
			}
		}
	case "cron":
		if s, e := ParseCron(stringField(fields(spec), "expr", "")); e == nil {
			if anchor := cronAnchor(cursor, created, now); anchor != nil {
				due = latestCron(s, *anchor, now, z)
			}
		}
	case "once":
		due = OnceAt(spec, z)
		if due != nil && due.After(now) {
			due = nil
		}
	}
	if due == nil {
		return now
	}
	return *due
}
func latestCron(s *Schedule, anchor, now Instant, z *time.Location) *Instant {
	for _, window := range []int64{1, 32, 400, math.MaxInt64} {
		start := anchor
		if floor := addDays(now, -window); floor != nil {
			start = later(anchor, *floor)
		}
		var last *Instant
		cur := start
		for i := 0; i < 2000; i++ {
			next := s.NextAfter(cur, z)
			if next == nil || next.After(now) {
				break
			}
			last = next
			cur = *next
		}
		if last != nil || start.Equal(anchor) {
			return last
		}
	}
	return nil
}
func NextRun(spec json.RawMessage, from Instant, z *time.Location) *Instant {
	h, m := at(spec)
	switch cadence(spec) {
	case "interval":
		return addMinutes(from, everyMin(spec))
	case "daily":
		return nextDaily(from, z, h, m)
	case "weekly":
		return nextWeekly(from, z, h, m, weekday(spec, false))
	case "cron":
		if s, e := ParseCron(stringField(fields(spec), "expr", "")); e == nil {
			return s.NextAfter(from, z)
		}
	case "once":
		v := OnceAt(spec, z)
		if v != nil && from.Before(*v) {
			return v
		}
	}
	return nil
}
func invalid(message string) error        { return core.Error{Kind: core.Invalid, Detail: message} }
func Validate(spec json.RawMessage) error { return ValidateAt(spec, chronotime.Now()) }
func ValidateAt(spec json.RawMessage, now Instant) error {
	if _, e := orderedjson.Decode(spec); e != nil {
		return invalid("invalid schedule JSON: " + e.Error())
	}
	f := fields(spec)
	switch c := cadence(spec); c {
	case "interval":
		raw, exists := f["every_min"]
		v, ok := integerField(f, "every_min")
		if exists && !ok {
			return invalid("schedule.every_min must be a whole number of minutes")
		}
		_ = raw
		if !ok {
			v = 60
		}
		if v < 5 {
			return invalid("schedule.every_min must be at least 5 minutes")
		}
		if v > 525600 {
			return invalid("schedule.every_min must be at most 525600 minutes (one year)")
		}
	case "daily":
		return checkAt(spec)
	case "weekly":
		if e := checkAt(spec); e != nil {
			return e
		}
		wd, ok := integerField(f, "weekday")
		if !ok {
			wd = 0
		}
		if wd < 0 || wd > 6 {
			return invalid("schedule.weekday must be 0..=6 (Mon..Sun)")
		}
	case "cron":
		expression := stringField(f, "expr", "")
		s, e := ParseCron(expression)
		if e != nil {
			return invalid("schedule.expr is not a valid cron expression: " + e.Error())
		}
		first := s.NextAfter(now, time.UTC)
		if first == nil {
			return invalid(fmt.Sprintf("schedule.expr '%s' never fires (no matching date)", expression))
		}
		horizon := addDays(*first, 8)
		prev := *first
		var gap *int64
		for i := 0; i < 48; i++ {
			if horizon == nil || prev.After(*horizon) {
				break
			}
			next := s.NextAfter(prev, time.UTC)
			if next == nil {
				break
			}
			n := next.Sub(prev).NumSeconds() / 60
			if gap == nil || n < *gap {
				v := n
				gap = &v
			}
			prev = *next
		}
		if gap != nil && *gap < 5 {
			return invalid(fmt.Sprintf("schedule.expr '%s' fires %d minute(s) apart; scheduled runs must be at least 5 minutes apart", expression, *gap))
		}
	case "once":
		if OnceAt(spec, time.UTC) == nil {
			return invalid("schedule.run_at must be an RFC3339 instant or a local 'YYYY-MM-DDTHH:MM'")
		}
	default:
		return invalid(fmt.Sprintf("schedule.cadence must be interval|daily|weekly|cron|once (got '%s')", c))
	}
	return nil
}
func checkAt(spec json.RawMessage) error {
	text := stringField(fields(spec), "at", "09:00")
	parts := strings.Split(text, ":")
	if len(parts) >= 2 {
		h, hOK := parseU32(strings.TrimSpace(parts[0]))
		m, mOK := parseU32(strings.TrimSpace(parts[1]))
		if hOK && mOK && h < 24 && m < 60 {
			return nil
		}
	}
	return invalid(fmt.Sprintf("schedule.at must be 'HH:MM' (got '%s')", text))
}
func Describe(spec json.RawMessage, z *time.Location) string {
	h, m := at(spec)
	switch cadence(spec) {
	case "interval":
		return fmt.Sprintf("every %d min", everyMin(spec))
	case "daily":
		return fmt.Sprintf("daily at %02d:%02d %s", h, m, zone(z))
	case "weekly":
		names := []string{"Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"}
		return fmt.Sprintf("weekly %s at %02d:%02d %s", names[weekday(spec, false)], h, m, zone(z))
	case "cron":
		return fmt.Sprintf("cron `%s` (%s)", stringField(fields(spec), "expr", ""), zone(z))
	case "once":
		return fmt.Sprintf("once at %s (%s)", stringField(fields(spec), "run_at", "?"), zone(z))
	}
	return cadence(spec)
}
func Rearms(wasEnabled bool, enabled *bool, oldSpec json.RawMessage, newSpec *json.RawMessage, oldTZ string, newTZ *string) bool {
	return !wasEnabled && enabled != nil && *enabled || newSpec != nil && !sameJSON(oldSpec, *newSpec) || newTZ != nil && *newTZ != oldTZ
}
func RearmsOnce(oldSpec json.RawMessage, newSpec *json.RawMessage) bool {
	return newSpec != nil && cadence(*newSpec) == "once" && !sameJSON(oldSpec, *newSpec)
}
func sameJSON(a, b json.RawMessage) bool {
	x, e := orderedjson.Decode(a)
	if e != nil {
		return false
	}
	y, e := orderedjson.Decode(b)
	return e == nil && sameValue(x, y)
}
func sameValue(x, y any) bool {
	switch a := x.(type) {
	case nil:
		return y == nil
	case string:
		b, ok := y.(string)
		return ok && a == b
	case bool:
		b, ok := y.(bool)
		return ok && a == b
	case json.Number:
		b, ok := y.(json.Number)
		if !ok {
			return false
		}
		af := strings.ContainsAny(string(a), ".eE")
		bf := strings.ContainsAny(string(b), ".eE")
		if af != bf {
			return false
		}
		if !af {
			return a == b
		}
		an, ae := strconv.ParseFloat(string(a), 64)
		bn, be := strconv.ParseFloat(string(b), 64)
		return ae == nil && be == nil && an == bn
	case []any:
		b, ok := y.([]any)
		if !ok || len(a) != len(b) {
			return false
		}
		for i, v := range a {
			if !sameValue(v, b[i]) {
				return false
			}
		}
		return true
	case *orderedjson.Object:
		b, ok := y.(*orderedjson.Object)
		if !ok || a.Len() != b.Len() {
			return false
		}
		same := true
		a.Range(func(k string, v any) bool { w, ok := b.Get(k); same = ok && sameValue(v, w); return same })
		return same
	}
	return false
}
