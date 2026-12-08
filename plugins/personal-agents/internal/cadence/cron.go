package cadence

import (
	"fmt"
	"github.com/itzikiusa/otto-plugin-personal-agents/internal/chronotime"
	"sort"
	"strings"
	"time"
)

type Schedule struct {
	minutes, hours, doms, months, dows []uint32
	domRestricted, dowRestricted       bool
}

func ParseCron(expression string) (*Schedule, error) {
	f := strings.Fields(expression)
	if len(f) != 5 {
		return nil, fmt.Errorf("expected 5 fields, got %d", len(f))
	}
	ranges := [][2]uint32{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 7}}
	values := make([][]uint32, 5)
	for i := range f {
		v, e := parseField(f[i], ranges[i][0], ranges[i][1])
		if e != nil {
			return nil, e
		}
		values[i] = v
	}
	seen := map[uint32]bool{}
	for _, v := range values[4] {
		if v == 7 {
			v = 0
		}
		seen[v] = true
	}
	dow := []uint32{}
	for v := range seen {
		dow = append(dow, v)
	}
	sort.Slice(dow, func(i, j int) bool { return dow[i] < dow[j] })
	return &Schedule{values[0], values[1], values[2], values[3], dow, strings.TrimSpace(f[2]) != "*", strings.TrimSpace(f[4]) != "*"}, nil
}
func parseField(field string, lo, hi uint32) ([]uint32, error) {
	seen := map[uint32]bool{}
	for _, p := range strings.Split(field, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			return nil, fmt.Errorf("empty field part")
		}
		base, step := p, uint32(1)
		if b, s, ok := strings.Cut(p, "/"); ok {
			base = b
			v, ok := parseU32(s)
			if !ok {
				return nil, fmt.Errorf("bad step '%s'", s)
			}
			if v == 0 {
				return nil, fmt.Errorf("step must be > 0")
			}
			step = v
		}
		start, end := lo, hi
		if base != "*" {
			if a, b, ok := strings.Cut(base, "-"); ok {
				var good bool
				start, good = parseU32(a)
				if !good {
					return nil, fmt.Errorf("bad range start '%s'", a)
				}
				end, good = parseU32(b)
				if !good {
					return nil, fmt.Errorf("bad range end '%s'", b)
				}
			} else {
				v, ok := parseU32(base)
				if !ok {
					return nil, fmt.Errorf("bad value '%s'", base)
				}
				start, end = v, v
			}
		}
		if start < lo || end > hi || start > end {
			return nil, fmt.Errorf("value out of range [%d,%d] in '%s'", lo, hi, p)
		}
		for v := uint64(start); v <= uint64(end); v += uint64(step) {
			seen[uint32(v)] = true
		}
	}
	out := []uint32{}
	for v := range seen {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	if len(out) == 0 {
		return nil, fmt.Errorf("no values")
	}
	return out, nil
}
func includes(values []uint32, n uint32) bool {
	for _, v := range values {
		if n == v {
			return true
		}
	}
	return false
}
func (s *Schedule) dayMatches(d time.Time) bool {
	dom := includes(s.doms, uint32(d.Day()))
	dow := includes(s.dows, uint32(d.Weekday()))
	if s.domRestricted && s.dowRestricted {
		return dom || dow
	}
	if s.domRestricted {
		return dom
	}
	if s.dowRestricted {
		return dow
	}
	return true
}
func (s *Schedule) gapMatches(from, to time.Time) bool {
	for steps := 0; from.Before(to) && steps < 24*60; steps++ {
		if includes(s.months, uint32(from.Month())) && s.dayMatches(from) && includes(s.hours, uint32(from.Hour())) && includes(s.minutes, uint32(from.Minute())) {
			return true
		}
		from = from.Add(time.Minute)
	}
	return false
}

func (s *Schedule) NextAfter(after Instant, z *time.Location) *Instant {
	secs := after.Unix()
	rem := secs % 60
	if rem < 0 {
		rem += 60
	}
	cand, e := chronotime.FromUnix(secs-rem+60, 0)
	if e != nil {
		return nil
	}
	limit := addDays(after, 366*4)
	if limit == nil {
		return nil
	}
	everyHour := len(s.hours) == 24
	for guard := 0; !cand.After(*limit) && guard < 5000000; guard++ {
		loc := local(cand, z)
		naive := wall(loc)
		if !everyHour {
			prev := addMinutes(cand, -1)
			if prev == nil {
				return nil
			}
			expected := wall(local(*prev, z)).Add(time.Minute)
			if naive.After(expected) && s.gapMatches(expected, naive) {
				v := cand
				return &v
			}
		}
		var next *Instant
		if !includes(s.months, uint32(loc.Month())) || !s.dayMatches(loc) {
			d := time.Date(loc.Year(), loc.Month(), loc.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, 1)
			next = resolveLocal(d, 0, z)
			if next == nil || !next.After(cand) {
				next = addMinutes(cand, 60)
			}
		} else if !includes(s.hours, uint32(loc.Hour())) {
			next = addMinutes(cand, int64(60-loc.Minute()))
		} else {
			if !everyHour {
				matches := exactLocal(naive, 0, z)
				if len(matches) > 1 && !matches[0].Equal(cand) {
					next = addMinutes(cand, 1)
				}
			}
			if next == nil {
				if includes(s.minutes, uint32(loc.Minute())) {
					v := cand
					return &v
				}
				next = addMinutes(cand, 1)
			}
		}
		if next == nil {
			return nil
		}
		cand = *next
	}
	return nil
}
