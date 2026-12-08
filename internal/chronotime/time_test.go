package chronotime

import (
	"encoding/json"
	"testing"
	"time"
)

func mustParse(t *testing.T, s string) Time {
	t.Helper()
	v, e := ParseRFC3339(s)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func TestChronoLeapIdentityAndOrdering(t *testing.T) {
	ordinary := mustParse(t, "2016-07-08T03:05:59.300Z")
	leap := mustParse(t, "2016-07-08T03:05:60.300Z")
	following := mustParse(t, "2016-07-08T03:06:00.300Z")
	if !ordinary.Before(leap) || !leap.Before(following) || leap.Equal(following) || leap.Compare(leap) != 0 {
		t.Fatal("leap ordering")
	}
	if leap.Unix() != ordinary.Unix() || leap.Nanosecond() != 1300000000 || !leap.LeapSecond() {
		t.Fatal("source Unix/subsecond identity")
	}
	if leap.RFC3339() != "2016-07-08T03:05:60.300+00:00" {
		t.Fatal(leap.RFC3339())
	}
	if _, e := leap.ToTime(); e == nil {
		t.Fatal("lossy conversion accepted")
	}
	v, e := ordinary.ToTime()
	if e != nil || v.Second() != 59 || v.Nanosecond() != 300000000 {
		t.Fatal(v, e)
	}
}
func TestChronoLeapJSONAndOffset(t *testing.T) {
	v := mustParse(t, "2016-07-08t05:05:60.123456789987+02:00")
	b, e := json.Marshal(v)
	if e != nil || string(b) != `"2016-07-08T03:05:60.123456789Z"` {
		t.Fatal(string(b), e)
	}
	var back Time
	if e = json.Unmarshal(b, &back); e != nil || !back.Equal(v) {
		t.Fatal(back, e)
	}
	for _, s := range []string{"2016-07-08 03:05:60.123456789z", "2016-07-08T01:05:60.123456789−02:00"} {
		if !mustParse(t, s).Equal(v) {
			t.Fatal(s)
		}
	}
	if e = json.Unmarshal([]byte(`null`), &back); e == nil {
		t.Fatal("null date accepted")
	}
}
func TestChronoStrictRFC3339Grammar(t *testing.T) {
	for _, s := range []string{"2016-07-08T3:05:60Z", "2016-07-08T03:05:61Z", "2016-07-08T03:05:60,1Z", "2016-07-08T03:05:60+24:00", "2016-07-08T03:05:60+01:60", "2016-07-08T03:05:60.Z", "2016-07-08T03:05:60Zjunk", "+10000-07-08T03:05:60Z"} {
		if _, e := ParseRFC3339(s); e == nil {
			t.Fatal(s)
		}
	}
}

// Fixtures are chrono 0.4.45 naive/datetime/mod.rs checked_add_signed doctests.
func TestChronoLeapAdditionFixtures(t *testing.T) {
	leap := mustParse(t, "2016-07-08T03:05:60.300Z")
	for _, tc := range []struct {
		d    time.Duration
		want string
	}{{0, "2016-07-08T03:05:60.300+00:00"}, {-500 * time.Millisecond, "2016-07-08T03:05:59.800+00:00"}, {500 * time.Millisecond, "2016-07-08T03:05:60.800+00:00"}, {800 * time.Millisecond, "2016-07-08T03:06:00.100+00:00"}, {10 * time.Second, "2016-07-08T03:06:09.300+00:00"}, {-10 * time.Second, "2016-07-08T03:05:50.300+00:00"}, {24 * time.Hour, "2016-07-09T03:05:59.300+00:00"}} {
		got, e := leap.CheckedAdd(DeltaFromDuration(tc.d))
		if e != nil || got.RFC3339() != tc.want {
			t.Fatal(tc.d, got.RFC3339(), tc.want, e)
		}
	}
}

// These deliberately non-normalized differences follow chrono's leap-aware
// time-of-day subtraction, not a Unix-nanosecond normalization shortcut.
func TestChronoLeapSubtractionFixtures(t *testing.T) {
	for _, tc := range []struct {
		a, b    string
		seconds int64
	}{{"2016-07-08T03:00:00Z", "2016-07-08T02:59:60Z", 1}, {"2016-07-08T03:00:60Z", "2016-07-08T02:59:60Z", 61}, {"2016-07-09T00:00:00Z", "2016-07-08T23:59:60Z", 0}, {"2016-07-08T23:59:60Z", "2016-07-09T00:00:00Z", 0}} {
		a := mustParse(t, tc.a)
		b := mustParse(t, tc.b)
		if got := a.Sub(b); got.NumSeconds() != tc.seconds || got.SubsecNanos() != 0 {
			t.Fatal(tc, got)
		}
	}
}
func TestChronoRangeAndWideDelta(t *testing.T) {
	min, e := FromTime(time.Date(-262143, 1, 1, 0, 0, 0, 0, time.UTC))
	if e != nil {
		t.Fatal(e)
	}
	max, e := FromTime(time.Date(262142, 12, 31, 23, 59, 59, 999999999, time.UTC))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = FromTime(time.Date(-262144, 12, 31, 0, 0, 0, 0, time.UTC)); e == nil {
		t.Fatal("year below source range")
	}
	if _, e = max.CheckedAdd(DeltaFromDuration(time.Nanosecond)); e == nil {
		t.Fatal("max overflow")
	}
	if _, e = min.CheckedAdd(DeltaFromDuration(-time.Nanosecond)); e == nil {
		t.Fatal("min overflow")
	}
	wide := max.Sub(min)
	if wide.NumSeconds() <= int64(10000*365*86400) {
		t.Fatal("wide delta truncated")
	}
	if _, e = wide.ToDuration(); e == nil {
		t.Fatal("wide conversion overflow")
	}
	if got := DeltaFromDuration(-1500 * time.Millisecond); got.NumSeconds() != -1 || got.SubsecNanos() != -500000000 {
		t.Fatal(got)
	}
	if _, e = FromUnix(0, 1000000000); e == nil {
		t.Fatal("leap on second other than59")
	}
	if _, e = FromUnix(-1, 1999999999); e != nil {
		t.Fatal("negative Unix leap", e)
	}
	if _, e = FromUnix(-1, 2000000000); e == nil {
		t.Fatal("fraction outside source range")
	}
}
func TestChronoAutoSIPrecisionAndOrdinaryBridge(t *testing.T) {
	for _, tc := range []struct{ input, want string }{{"2026-10-23T03:00:00.1Z", "2026-10-23T03:00:00.100+00:00"}, {"2026-10-23T03:00:00.1234Z", "2026-10-23T03:00:00.123400+00:00"}, {"2026-10-23T03:00:00.1234567Z", "2026-10-23T03:00:00.123456700+00:00"}, {"0000-01-01T00:00:00Z", "0000-01-01T00:00:00+00:00"}} {
		v := mustParse(t, tc.input)
		if v.RFC3339() != tc.want {
			t.Fatal(v.RFC3339(), tc.want)
		}
		goTime, e := v.ToTime()
		if e != nil {
			t.Fatal(e)
		}
		back, e := FromTime(goTime)
		if e != nil || !back.Equal(v) {
			t.Fatal(back, e)
		}
	}
}

// DateTime<Utc>'s serde visitor uses its relaxed FromStr parser, distinct
// from the strict parse_from_rfc3339 used by stored token timestamps.
func TestChronoJSONUsesSourceRelaxedParser(t *testing.T) {
	for _, input := range []string{`"2012-12-12T12:12:12Z"`, `"2012-  12-12T12:  12:12Z"`, `" 2012-12-12 12:12:12 UTC  "`, `"2012-12-12T12:12:12+0000"`} {
		var v Time
		if e := json.Unmarshal([]byte(input), &v); e != nil || v.RFC3339() != "2012-12-12T12:12:12+00:00" {
			t.Fatal(input, v, e)
		}
	}
	for _, year := range []int{-262143, -1, 10000, 262142} {
		v, e := FromTime(time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC))
		if e != nil {
			t.Fatal(e)
		}
		b, e := json.Marshal(v)
		if e != nil {
			t.Fatal(e)
		}
		var back Time
		if e = json.Unmarshal(b, &back); e != nil || !back.Equal(v) {
			t.Fatal(string(b), back, e)
		}
	}
}
