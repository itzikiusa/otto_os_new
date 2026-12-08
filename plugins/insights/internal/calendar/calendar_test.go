package calendar

import (
	"math"
	"testing"
	"time"
)

func date(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }
func checkPeriod(t *testing.T, k Kind, now time.Time, s, e string) {
	t.Helper()
	a, b := DuePeriod(k, now)
	if a.Format("2006-01-02") != s || b.Format("2006-01-02") != e {
		t.Fatal(a, b)
	}
}
func TestSourceKindPeriodAndWord(t *testing.T) {
	for _, tc := range []struct {
		k    Kind
		p, w string
	}{{Day, "day", "daily"}, {Week, "week", "weekly"}, {Month, "month", "monthly"}} {
		if tc.k.Period() != tc.p || tc.k.Word() != tc.w {
			t.Fatal(tc)
		}
	}
	if k, ok := FromPeriod("Week"); !ok || k != Week {
		t.Fatal(k, ok)
	}
	if k, ok := FromPeriod("monthly"); !ok || k != Month {
		t.Fatal(k, ok)
	}
	if _, ok := FromPeriod("year"); ok {
		t.Fatal("year accepted")
	}
}
func TestSourceDueDayIsYesterday(t *testing.T) {
	checkPeriod(t, Day, date(2026, 6, 18), "2026-06-17", "2026-06-17")
}
func TestSourceDueWeekIsPreviousISOWeekMonSun(t *testing.T) {
	checkPeriod(t, Week, date(2026, 6, 18), "2026-06-08", "2026-06-14")
	a, b := DuePeriod(Week, date(2026, 6, 18))
	if a.Weekday() != time.Monday || b.Weekday() != time.Sunday {
		t.Fatal(a, b)
	}
}
func TestSourceDueWeekOnAMondayUsesFullPriorWeek(t *testing.T) {
	checkPeriod(t, Week, date(2026, 6, 15), "2026-06-08", "2026-06-14")
}
func TestSourceDueMonthIsPreviousCalendarMonth(t *testing.T) {
	checkPeriod(t, Month, date(2026, 6, 18), "2026-05-01", "2026-05-31")
}
func TestSourceDueMonthJanuaryRollsToPreviousDecember(t *testing.T) {
	checkPeriod(t, Month, date(2026, 1, 10), "2025-12-01", "2025-12-31")
}
func TestSourcePeriodKeyFormat(t *testing.T) {
	if got := PeriodKey(Week, date(2026, 6, 10), date(2026, 6, 16)); got != "weekly:20260610_20260616" {
		t.Fatal(got)
	}
}
func TestSourceRequestedPeriodMatchesCollectorCalendarAndOffset(t *testing.T) {
	for _, tc := range []struct {
		k    Kind
		n    int64
		want string
	}{{Day, 2, "daily:20251230_20251230"}, {Week, 1, "weekly:20251222_20251228"}, {Month, 2, "monthly:20251101_20251130"}, {Day, 0, "daily:20260101_20260101"}} {
		a, b, ok := RequestedPeriod(tc.k, tc.n, date(2026, 1, 1))
		if !ok || PeriodKey(tc.k, a, b) != tc.want {
			t.Fatal(tc, a, b, ok)
		}
	}
	a, b, ok := RequestedPeriod(Month, 1, date(2024, 3, 31))
	if !ok || PeriodKey(Month, a, b) != "monthly:20240201_20240229" {
		t.Fatal(a, b, ok)
	}
	if _, _, ok := RequestedPeriod(Week, math.MaxInt64, date(2026, 1, 1)); ok {
		t.Fatal("overflow accepted")
	}
	if _, _, ok := RequestedPeriod(Day, -1, date(2026, 1, 1)); ok {
		t.Fatal("negative accepted")
	}
}

func TestScheduledDayUsesCollectorCalendarAcrossUTCMidnight(t *testing.T) {
	for _, tt := range []struct {
		now  time.Time
		want string
	}{
		{time.Date(2026, 9, 30, 23, 30, 0, 0, time.FixedZone("GMT-7", -7*60*60)), "daily:20260929_20260929"},
		{time.Date(2026, 10, 1, 0, 30, 0, 0, time.FixedZone("GMT+3", 3*60*60)), "daily:20260930_20260930"},
	} {
		start, end := DuePeriod(Day, tt.now)
		if got := PeriodKey(Day, start, end); got != tt.want {
			t.Errorf("DuePeriod at %s: got %s, want %s", tt.now, got, tt.want)
		}
	}
}
