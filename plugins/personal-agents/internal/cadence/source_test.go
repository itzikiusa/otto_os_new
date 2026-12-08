package cadence

import (
	"encoding/json"
	"github.com/itzikiusa/otto-plugin-personal-agents/internal/chronotime"
	"strings"
	"testing"
)

func stamp(t *testing.T, s string) chronotime.Time {
	t.Helper()
	v, e := chronotime.ParseRFC3339(s)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func optional(t *testing.T, s string) *chronotime.Time { v := stamp(t, s); return &v }
func requireInstant(t *testing.T, got *chronotime.Time, want string) {
	t.Helper()
	if want == "" {
		if got != nil {
			t.Fatalf("expected None; got %s", got)
		}
		return
	}
	v := stamp(t, want)
	if got == nil || !got.Equal(v) {
		t.Fatalf("got %v; want %s", got, want)
	}
}

// Source cadence.rs: interval defaults/floor/bounds and daily/weekly slots.
func TestSourceDueDefaultsAndValidation(t *testing.T) {
	utc := TaskTZ("UTC")
	s := json.RawMessage(`{"cadence":"interval","every_min":60}`)
	if !IsDue(s, nil, stamp(t, "2026-06-26T00:00:00Z"), utc) {
		t.Fatal("never run interval")
	}
	last := optional(t, "2026-06-26T10:00:00Z")
	if IsDue(s, last, stamp(t, "2026-06-26T10:30:00Z"), utc) {
		t.Fatal("within window")
	}
	if IsDue(json.RawMessage(`{"every_min":1}`), last, stamp(t, "2026-06-26T10:02:00Z"), utc) || !IsDue(json.RawMessage(`{"every_min":1}`), last, stamp(t, "2026-06-26T10:06:00Z"), utc) {
		t.Fatal("source 5min floor")
	}
	for _, raw := range []string{`{"every_min":1}`, `{"every_min":"30"}`, `{"every_min":7.5}`, `{"every_min":525601}`, `{"cadence":"monthly"}`, `{"cadence":"daily","at":"25:00"}`, `{"cadence":"weekly","at":"03:00","weekday":9}`} {
		if e := Validate(json.RawMessage(raw)); e == nil {
			t.Fatal(raw)
		}
	}
	for _, raw := range []string{`{}`, `{"every_min":60}`, `{"every_min":525600}`, `{"cadence":"daily","at":"09:00"}`} {
		if e := Validate(json.RawMessage(raw)); e != nil {
			t.Fatalf("%s: %v", raw, e)
		}
	}
	requireInstant(t, NextRun(s, *last, utc), "2026-06-26T11:00:00Z")
	huge := json.RawMessage(`{"every_min":1000000000000}`)
	requireInstant(t, NextRun(huge, *last, utc), "")
	if got := ServedOccurrence(huge, last, nil, stamp(t, "2026-06-26T10:01:00Z"), utc); !got.Equal(stamp(t, "2026-06-26T10:01:00Z")) {
		t.Fatal(got)
	}
}

// Exact source DST examples; a wildcard hour follows real elapsed time,
// while fixed-hour cron fires only on the first repeated local hour.
func TestSourceCronDSTAndVixieSemantics(t *testing.T) {
	for _, tc := range []struct{ expression, zone, after, want string }{
		{"0 9 * * *", "UTC", "2026-06-26T08:00:00Z", "2026-06-26T09:00:00Z"},
		{"*/15 * * * *", "UTC", "2026-06-26T09:07:00Z", "2026-06-26T09:15:00Z"},
		{"0 9 * * 1", "UTC", "2026-06-26T10:00:00Z", "2026-06-29T09:00:00Z"},
		{"0 9,17 * * 1-5", "UTC", "2026-06-26T10:00:00Z", "2026-06-26T17:00:00Z"},
		{"0 9 * * *", "Asia/Jerusalem", "2026-10-24T06:00:00Z", "2026-10-25T07:00:00Z"},
		{"30 1 * * *", "Asia/Jerusalem", "2026-10-24T22:00:00Z", "2026-10-24T22:30:00Z"},
		{"30 1 * * *", "Asia/Jerusalem", "2026-10-24T22:30:00Z", "2026-10-25T23:30:00Z"},
		{"30 1 * * *", "Asia/Jerusalem", "2026-10-24T23:10:00Z", "2026-10-25T23:30:00Z"},
		{"0 * * * *", "Asia/Jerusalem", "2026-10-24T22:00:00Z", "2026-10-24T23:00:00Z"},
		{"30 2 * * *", "Asia/Jerusalem", "2026-03-26T12:00:00Z", "2026-03-27T00:00:00Z"},
		{"30 2 * * *", "Asia/Jerusalem", "2026-03-27T00:00:00Z", "2026-03-27T23:30:00Z"},
		{"*/15 * * * *", "Asia/Jerusalem", "2026-03-26T23:50:00Z", "2026-03-27T00:00:00Z"},
		{"30 2 * * *", "Europe/Berlin", "2026-03-28T12:00:00Z", "2026-03-29T01:00:00Z"},
		{"30 2 * * *", "Europe/Berlin", "2026-10-25T00:30:00Z", "2026-10-26T01:30:00Z"},
	} {
		t.Run(tc.zone+tc.expression+tc.after, func(t *testing.T) {
			sched, e := ParseCron(tc.expression)
			if e != nil {
				t.Fatal(e)
			}
			requireInstant(t, sched.NextAfter(stamp(t, tc.after), TaskTZ(tc.zone)), tc.want)
		})
	}
	for _, bad := range []string{"0 9 * *", "99 9 * * 1", "0 9 * * 9", "*/0 * * * *", "* * * * *", "*/2 * * * *", "0,1 9 * * *", "0 0 31 2 *"} {
		raw, _ := json.Marshal(map[string]string{"cadence": "cron", "expr": bad})
		if e := Validate(raw); e == nil {
			t.Fatal(bad)
		}
	}
	for _, good := range []string{"*/5 * * * *", "0 9 * * 1-5", "0,30 * * * *", "0 0 1 * *", "0 0 29 2 *"} {
		raw, _ := json.Marshal(map[string]string{"cadence": "cron", "expr": good})
		if e := Validate(raw); e != nil {
			t.Fatalf("%s: %v", good, e)
		}
	}
}

func TestSourceOnceResolvesGapOverlapAndExplicitOffset(t *testing.T) {
	for _, tc := range []struct{ raw, zone, want string }{
		{`{"cadence":"once","run_at":"2026-09-24T17:00"}`, "Asia/Jerusalem", "2026-09-24T14:00:00Z"},
		{`{"cadence":"once","run_at":"2026-09-24 17:00"}`, "Asia/Jerusalem", "2026-09-24T14:00:00Z"},
		{`{"cadence":"once","run_at":"2026-09-24T17:00:00+00:00"}`, "Asia/Jerusalem", "2026-09-24T17:00:00Z"},
		{`{"cadence":"once","run_at":"2026-03-08T02:30"}`, "America/New_York", "2026-03-08T07:00:00Z"},
		{`{"cadence":"once","run_at":"2026-11-01T01:30"}`, "America/New_York", "2026-11-01T05:30:00Z"},
	} {
		requireInstant(t, OnceAt(json.RawMessage(tc.raw), TaskTZ(tc.zone)), tc.want)
	}
	s := json.RawMessage(`{"cadence":"once","run_at":"2026-09-24T17:00:00Z"}`)
	utc := TaskTZ("UTC")
	if IsDue(s, nil, stamp(t, "2026-09-24T16:59:00Z"), utc) || !IsDue(s, nil, stamp(t, "2026-09-25T08:00:00Z"), utc) || IsDue(s, optional(t, "2026-09-24T17:00:00Z"), stamp(t, "2026-09-25T08:00:00Z"), utc) {
		t.Fatal("once due")
	}
	if EffectiveCursor(s, nil, optional(t, "2026-09-24T12:00:00Z")) != nil {
		t.Fatal("arming is not firing")
	}
	requireInstant(t, NextRun(s, stamp(t, "2026-09-24T17:00:00Z"), utc), "")
	if !strings.HasPrefix(Describe(s, utc), "once at 2026-09-24T17:00:00Z") {
		t.Fatal(Describe(s, utc))
	}
}

func TestSourceCatchupCursorAndServedSlot(t *testing.T) {
	utc := TaskTZ("UTC")
	s := json.RawMessage(`{"cadence":"cron","expr":"0 9 * * 1"}`)
	created := optional(t, "2026-06-28T12:00:00Z")
	now := stamp(t, "2026-06-29T10:00:00Z")
	if IsDue(s, nil, now, utc) || !IsDueSince(s, nil, created, now, utc) {
		t.Fatal("first-fire lookback")
	}
	if EffectiveCursor(s, nil, created) != nil {
		t.Fatal("never-run cron keeps lookback")
	}
	daily := json.RawMessage(`{"cadence":"daily","at":"09:00"}`)
	armed := optional(t, "2026-06-01T15:00:00Z")
	cur := EffectiveCursor(daily, nil, armed)
	if IsDue(daily, cur, stamp(t, "2026-06-01T15:01:00Z"), utc) || !IsDue(daily, cur, stamp(t, "2026-06-02T09:00:00Z"), utc) {
		t.Fatal("daily arm")
	}
	for _, raw := range []string{`{"cadence":"cron","expr":"*/5 * * * *"}`, `{"cadence":"interval","every_min":5}`} {
		s := json.RawMessage(raw)
		cursor := optional(t, "2026-06-26T01:00:00Z")
		wake := stamp(t, "2026-06-26T09:02:00Z")
		served := ServedOccurrence(s, cursor, nil, wake, utc)
		if !served.Equal(stamp(t, "2026-06-26T09:00:00Z")) || IsDue(s, &served, wake, utc) {
			t.Fatalf("backlog %s %s", raw, served)
		}
	}
	cron := json.RawMessage(`{"cadence":"cron","expr":"*/5 * * * *"}`)
	served := ServedOccurrence(cron, optional(t, "2026-06-26T09:00:00Z"), nil, stamp(t, "2026-06-26T09:05:00Z"), utc)
	if !IsDue(cron, &served, stamp(t, "2026-06-26T09:12:00Z"), utc) {
		t.Fatal("completion clock hid next slot")
	}
}

func TestSourceWrongTypedOptionFallbacks(t *testing.T) {
	for _, raw := range []string{`{"cadence":null}`, `{"cadence":12}`, `{"cadence":"daily","at":null}`, `{"cadence":"weekly","weekday":"9"}`} {
		if e := Validate(json.RawMessage(raw)); e != nil {
			t.Fatalf("source fallback %s: %v", raw, e)
		}
	}
	if got := Describe(json.RawMessage(`{"cadence":null}`), TaskTZ("UTC")); got != "every 60 min" {
		t.Fatal(got)
	}
	requireInstant(t, NextRun(json.RawMessage(`{"cadence":"daily","at":null}`), stamp(t, "2026-06-26T08:00:00Z"), TaskTZ("UTC")), "2026-06-26T09:00:00Z")
}
