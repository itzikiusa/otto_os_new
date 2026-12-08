// Package cadence implements the source pure schedule/cron calendar rules.
// Instants retain chrono's range and leap identity; no timers run here.
package cadence

import (
	"encoding/json"
	"math"
	"otto/internal/chronotime"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

type Instant = chronotime.Time

func TaskTZ(name string) *time.Location {
	name = strings.TrimSpace(name)
	if name == "" || name == "Local" {
		return time.UTC
	}
	z, e := time.LoadLocation(name)
	if e != nil {
		return time.UTC
	}
	return z
}
func zone(z *time.Location) *time.Location {
	if z == nil {
		return time.UTC
	}
	return z
}
func fields(raw json.RawMessage) map[string]json.RawMessage {
	var out map[string]json.RawMessage
	_ = json.Unmarshal(raw, &out)
	return out
}
func stringField(m map[string]json.RawMessage, key, otherwise string) string {
	raw := strings.TrimSpace(string(m[key]))
	if raw == "" || raw[0] != '"' {
		return otherwise
	}
	var out string
	if json.Unmarshal(m[key], &out) != nil {
		return otherwise
	}
	return out
}
func integerField(m map[string]json.RawMessage, key string) (int64, bool) {
	raw := strings.TrimSpace(string(m[key]))
	if raw == "" || raw[0] != '-' && (raw[0] < '0' || raw[0] > '9') {
		return 0, false
	}
	var n json.Number
	if json.Unmarshal(m[key], &n) != nil {
		return 0, false
	}
	v, e := strconv.ParseInt(string(n), 10, 64)
	return v, e == nil
}
func cadence(raw json.RawMessage) string { return stringField(fields(raw), "cadence", "interval") }
func everyMin(raw json.RawMessage) int64 {
	n, ok := integerField(fields(raw), "every_min")
	if !ok {
		n = 60
	}
	return max(n, 5)
}
func addSeconds(t Instant, seconds int64) *Instant {
	d, e := chronotime.DeltaSeconds(seconds)
	if e != nil {
		return nil
	}
	v, e := t.CheckedAdd(d)
	if e != nil {
		return nil
	}
	return &v
}
func addMinutes(t Instant, minutes int64) *Instant {
	if minutes > math.MaxInt64/60 || minutes < math.MinInt64/60 {
		return nil
	}
	return addSeconds(t, minutes*60)
}
func addDays(t Instant, days int64) *Instant {
	d, e := chronotime.DeltaDays(days)
	if e != nil {
		return nil
	}
	v, e := t.CheckedAdd(d)
	if e != nil {
		return nil
	}
	return &v
}
func later(a, b Instant) Instant {
	if a.Before(b) {
		return b
	}
	return a
}
func copyInstant(t *Instant) *Instant {
	if t == nil {
		return nil
	}
	v := *t
	return &v
}
func local(t Instant, z *time.Location) time.Time { return time.Unix(t.Unix(), 0).In(zone(z)) }
func wall(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), 0, time.UTC)
}
func day(t Instant, z *time.Location) time.Time {
	v := local(t, z)
	return time.Date(v.Year(), v.Month(), v.Day(), 0, 0, 0, 0, time.UTC)
}

// Enumerate offsets around the local date, then verify inverse conversions.
// time.Date alone chooses an unspecified overlap/gap side. Source chooses the
// earlier overlap instant and advances the wall clock by minute through a gap.
func exactLocal(naive time.Time, nanos uint32, z *time.Location) []Instant {
	z = zone(z)
	offsets := map[int]bool{}
	for h := -72; h <= 72; h += 6 {
		_, offset := naive.Add(time.Duration(h) * time.Hour).In(z).Zone()
		offsets[offset] = true
	}
	out := []Instant{}
	for offset := range offsets {
		candidate := naive.Add(-time.Duration(offset) * time.Second)
		if !wall(candidate.In(z)).Equal(naive) {
			continue
		}
		v, e := chronotime.FromUnix(candidate.Unix(), nanos)
		if e == nil {
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Before(out[j]) })
	return out
}
func resolveLocal(naive time.Time, nanos uint32, z *time.Location) *Instant {
	for i := 0; i <= 24*60; i++ {
		if candidates := exactLocal(naive, nanos, z); len(candidates) > 0 {
			v := candidates[0]
			return &v
		}
		naive = naive.Add(time.Minute)
	}
	return nil
}
func scheduledOn(d time.Time, z *time.Location, h, m uint32) *Instant {
	return resolveLocal(time.Date(d.Year(), d.Month(), d.Day(), int(h), int(m), 0, 0, time.UTC), 0, z)
}
func parseU32(raw string) (uint32, bool) {
	if strings.HasPrefix(raw, "+") {
		raw = raw[1:]
	}
	if raw == "" {
		return 0, false
	}
	for _, c := range raw {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	v, e := strconv.ParseUint(raw, 10, 32)
	return uint32(v), e == nil
}
func at(raw json.RawMessage) (uint32, uint32) {
	text := stringField(fields(raw), "at", "")
	parts := strings.Split(text, ":")
	if len(parts) > 0 {
		h, ok := parseU32(strings.TrimSpace(parts[0]))
		m := uint32(0)
		if len(parts) > 1 {
			var good bool
			m, good = parseU32(strings.TrimSpace(parts[1]))
			ok = ok && good
		}
		if ok {
			return min(h, 23), min(m, 59)
		}
	}
	return 9, 0
}
func weekday(raw json.RawMessage, wrap bool) uint32 {
	v, ok := integerField(fields(raw), "weekday")
	if !ok {
		v = 0
	}
	if wrap {
		return min(uint32(v), 6)
	}
	return uint32(min(max(v, 0), 6))
}
func monday(d time.Time) uint32 { return uint32((int(d.Weekday()) + 6) % 7) }
func nextDaily(cursor Instant, z *time.Location, h, m uint32) *Instant {
	d := day(cursor, z)
	v := scheduledOn(d, z, h, m)
	if v != nil && cursor.Before(*v) {
		return v
	}
	return scheduledOn(d.AddDate(0, 0, 1), z, h, m)
}
func nextWeekly(cursor Instant, z *time.Location, h, m, wd uint32) *Instant {
	d := day(cursor, z)
	for i := 0; i < 8; i++ {
		if monday(d) == wd {
			v := scheduledOn(d, z, h, m)
			if v != nil && cursor.Before(*v) {
				return v
			}
		}
		d = d.AddDate(0, 0, 1)
	}
	return nil
}
func latestDaily(now Instant, z *time.Location, h, m uint32) *Instant {
	d := day(now, z)
	v := scheduledOn(d, z, h, m)
	if v != nil && !v.After(now) {
		return v
	}
	v = scheduledOn(d.AddDate(0, 0, -1), z, h, m)
	if v != nil && !v.After(now) {
		return v
	}
	return nil
}
func latestWeekly(now Instant, z *time.Location, h, m, wd uint32) *Instant {
	d := day(now, z)
	for i := 0; i < 8; i++ {
		if monday(d) == wd {
			if v := scheduledOn(d, z, h, m); v != nil && !v.After(now) {
				return v
			}
		}
		d = d.AddDate(0, 0, -1)
	}
	return nil
}

var localPattern = regexp.MustCompile(`^([+-]?[0-9]+)-([0-9]{1,2})-([0-9]{1,2})T([0-9]{1,2}):([0-9]{1,2})(?::([0-9]{1,2}))?$`)

func OnceAt(raw json.RawMessage, z *time.Location) *Instant {
	s := strings.TrimSpace(stringField(fields(raw), "run_at", ""))
	if v, e := chronotime.ParseRFC3339(s); e == nil {
		return &v
	}
	s = strings.Replace(s, " ", "T", 1)
	parts := localPattern.FindStringSubmatch(s)
	if parts == nil {
		return nil
	}
	n := make([]int, 6)
	for i := 0; i < 6; i++ {
		if parts[i+1] == "" {
			continue
		}
		v, e := strconv.Atoi(parts[i+1])
		if e != nil {
			return nil
		}
		n[i] = v
	}
	if n[0] < chronotime.MinYear || n[0] > chronotime.MaxYear || n[1] < 1 || n[1] > 12 || n[2] < 1 || n[2] > 31 || n[3] > 23 || n[4] > 59 || n[5] > 60 {
		return nil
	}
	seconds := n[5]
	nanos := uint32(0)
	if seconds == 60 {
		seconds = 59
		nanos = 1000000000
	}
	naive := time.Date(n[0], time.Month(n[1]), n[2], n[3], n[4], seconds, 0, time.UTC)
	if naive.Year() != n[0] || int(naive.Month()) != n[1] || naive.Day() != n[2] {
		return nil
	}
	return resolveLocal(naive, nanos, z)
}
