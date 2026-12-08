package monitor

import (
	"strings"
	"testing"
	"time"
)

func TestSourceMonitorWindowAndIdentifiers(t *testing.T) {
	for _, tc := range []struct {
		s    string
		want time.Duration
	}{{"6h", 6 * time.Hour}, {"7d", 7 * 24 * time.Hour}, {"30m", 30 * time.Minute}, {"", 24 * time.Hour}, {" +1h ", time.Hour}} {
		got, e := ParseWindow(tc.s)
		if e != nil || got != tc.want {
			t.Fatal(tc, got, e)
		}
	}
	for _, s := range []string{"1y", "0h", "91d", "1é", "5µ", "1_0h", "9999999999999d"} {
		if _, e := ParseWindow(s); e == nil {
			t.Fatal(s)
		}
	}
	if _, e := ParseWindow("9999999999999d"); e == nil || !strings.Contains(e.Error(), "window must be at most 90d") {
		t.Fatal(e)
	}
	for _, s := range []string{"http_requests_total", "gowithdrawal-confsrv", "A_b.1:/-"} {
		if !IdentOK(s) {
			t.Fatal(s)
		}
	}
	for _, s := range []string{"x; DROP", "", "a'b", "é", strings.Repeat("a", 129)} {
		if IdentOK(s) {
			t.Fatal(s)
		}
	}
}
func TestSourceMonitorSampleTierPlanner(t *testing.T) {
	now := int64(1790000000)
	for _, tc := range []struct {
		back, until int64
		step        uint32
		want        Tier
	}{{600, 0, 0, RawTier}, {23 * 60, 0, 0, RawTier}, {24 * 60, 0, 0, RollupTier(Rollup1M)}, {3600, 0, 0, RollupTier(Rollup1M)}, {6 * 3600, 0, 0, RollupTier(Rollup5M)}, {86400, 0, 0, RollupTier(Rollup1H)}, {7 * 86400, 0, 0, RollupTier(Rollup1H)}, {86400, 0, 1500, RollupTier(Rollup5M)}, {6 * 3600, 0, 180, RollupTier(Rollup1M)}, {3600, 0, 30, RawTier}, {25 * 3600, 3600, 0, RollupTier(Rollup1H)}, {7*86400 + 900, 7*86400 - 900, 0, RollupTier(Rollup5M)}, {30*86400 + 900, 30*86400 - 900, 0, RollupTier(Rollup1H)}} {
		var step *uint32
		if tc.step != 0 {
			step = &tc.step
		}
		if got := PlanSpan(now, tc.back, tc.until, step).Tier; got != tc.want {
			t.Fatal(tc, got)
		}
	}
	now = 1790001234
	s := PlanSpan(now, 86400, 0, nil)
	if s.From%3600 != 0 || s.From > now-86400 || s.From <= now-86400-3600 || s.To != nil || s.Secs != now-s.From {
		t.Fatal(s)
	}
	b := PlanSpan(now, 25*3600, 3600, nil)
	if b.To == nil || *b.To-b.From != 86400 || b.Secs != 86400 {
		t.Fatal(b)
	}
	raw := PlanSpan(now, 600, 0, nil)
	if raw.From != now-600 || raw.Secs != 600 {
		t.Fatal(raw)
	}
	thin := SpanOn(RollupTier(Rollup1H), now, 1800, 900)
	if thin.To == nil || *thin.To-thin.From != 3600 {
		t.Fatal(thin)
	}
	if !strings.Contains(raw.Source(""), "FROM k8s_samples WHERE ts >= toDateTime(") || !strings.Contains(s.Source(" AND metric = 'x'"), "FROM k8s_samples_1h WHERE t >= toDateTime(") || !strings.Contains(b.Source(""), " AND t < toDateTime(") {
		t.Fatal("uniform source")
	}
	// div_euclid must round pre-epoch timestamps down, not toward zero.
	pre := SpanOn(RollupTier(Rollup1M), 0, 1, 0)
	if pre.From != -60 {
		t.Fatal(pre)
	}
}
func TestSourceMonitorChartStepAlignment(t *testing.T) {
	for _, tc := range []struct{ in, want uint32 }{{30, 30}, {90, 120}, {1440, 1500}, {3601, 7200}, {0, 10}} {
		if got := AlignStep(tc.in); got != tc.want {
			t.Fatal(tc, got)
		}
	}
	for _, tc := range []struct {
		step   uint32
		window int64
		want   uint32
	}{{30, 3600, 60}, {30, 600, 30}, {1440, 86400, 3600}, {2160, 86400, 3600}, {10080, 7 * 86400, 10800}, {540, 6 * 3600, 600}} {
		if got := ChartStep(tc.step, tc.window); got != tc.want {
			t.Fatal(tc, got)
		}
	}
	if WideStep(30, 600) != 60 {
		t.Fatal("wide finer than minute")
	}
}
func TestSourceMonitorWidePlannerStitchesContiguousTotals(t *testing.T) {
	for _, tc := range []struct {
		back, until int64
		want        WideTier
	}{{600, 0, Wide1M}, {3600, 0, Wide1M}, {6 * 3600, 0, Wide5M}, {86400, 0, Wide1H}, {25 * 3600, 3600, Wide1H}, {30 * 86400, 0, Wide1H}} {
		if got := PlanWSpan(1790000000, tc.back, tc.until, nil).Tier; got != tc.want {
			t.Fatal(tc, got)
		}
	}
	now := int64(1790001234)
	base := PlanWSpan(now, 3600, 0, nil)
	parts := PlanTotal(now, 3600, 0)
	if len(parts) != 3 || parts[0].Tier != Wide1M || parts[1].Tier != Wide5M || parts[2].Tier != Wide1M {
		t.Fatal(parts)
	}
	if parts[0].From != base.From || *parts[0].To != parts[1].From || *parts[1].To != parts[2].From || parts[2].To != nil || parts[1].From%300 != 0 || PartsSecs(parts, now) != base.Secs {
		t.Fatal(parts)
	}
	if !parts[0].Closed(now) || !parts[1].Closed(now) || parts[2].Closed(now) {
		t.Fatal(parts)
	}
	b := PlanTotal(now, 25*3600, 3600)
	if len(b) != 1 || !b[0].Closed(now) || b[0].Secs != 86400 {
		t.Fatal(b)
	}
	if len(PlanTotal(1790001000+30, 3600+30, 0)) != 2 || PartsSecs(nil, now) != 1 {
		t.Fatal("aligned head")
	}
	if parts[1].Table(PodLevel) != "k8s_pod_5m" || parts[1].Table(WorkloadLevel) != "k8s_wl_5m" {
		t.Fatal("table")
	}
}
