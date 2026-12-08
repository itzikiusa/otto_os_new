package monitor

// Source: monitor/queries.rs sample and wide span planners. Bounds are Unix
// seconds; epoch-aligned integer buckets avoid local-time/DST changes.
import (
	"fmt"
	"otto/internal/k8s"
	"time"
)

const MinBuckets int64 = 24

type Tier struct {
	Raw    bool
	Rollup Rollup
}

var RawTier = Tier{Raw: true}

func RollupTier(r Rollup) Tier { return Tier{Rollup: r} }
func (t Tier) Grain() int64 {
	if t.Raw {
		return 1
	}
	return t.Rollup.Grain
}
func (t Tier) Table() string {
	if t.Raw {
		return "k8s_samples"
	}
	return t.Rollup.Table
}

type Span struct {
	Tier Tier
	From int64
	To   *int64
	Secs int64
}

func divEuclid(n, d int64) int64 {
	q := n / d
	if n%d < 0 {
		q--
	}
	return q
}
func unixBounds(grain, now, back, until int64) (int64, *int64) {
	from := divEuclid(now-max(back, 1), grain) * grain
	var to *int64
	if until > 0 {
		v := max(divEuclid(now-until, grain)*grain, from+grain)
		to = &v
	}
	return from, to
}
func boundSeconds(from int64, to *int64, now int64) int64 {
	end := now
	if to != nil {
		end = *to
	}
	return max(end-from, 1)
}
func PlanSpan(now, back, until int64, step *uint32) Span {
	back = max(back, 1)
	until = max(0, min(until, back-1))
	width := back - until
	stepOK := func(g int64) bool { return step == nil || int64(*step)%g == 0 }
	holds := func(days uint32) bool { return back <= int64(days)*86400 }
	for i := len(Rollups) - 1; i >= 0; i-- {
		r := Rollups[i]
		if r.Grain*MinBuckets <= width && stepOK(r.Grain) && holds(r.KeepDays) {
			return SpanOn(RollupTier(r), now, back, until)
		}
	}
	if holds(RawKeepDays) {
		return SpanOn(RawTier, now, back, until)
	}
	for _, r := range Rollups {
		if stepOK(r.Grain) && holds(r.KeepDays) {
			return SpanOn(RollupTier(r), now, back, until)
		}
	}
	return SpanOn(RollupTier(Rollup1H), now, back, until)
}
func SpanOn(tier Tier, now, back, until int64) Span {
	from, to := unixBounds(tier.Grain(), now, back, until)
	return SpanBetween(tier, from, to, now)
}
func SpanBetween(tier Tier, from int64, to *int64, now int64) Span {
	var end *int64
	if to != nil {
		v := *to
		end = &v
	}
	return Span{tier, from, end, boundSeconds(from, to, now)}
}
func (s Span) IsRaw() bool { return s.Tier.Raw }
func spanTimeFilter(col string, from int64, to *int64) string {
	q := fmt.Sprintf("%s >= toDateTime(%d)", col, from)
	if to != nil {
		q += fmt.Sprintf(" AND %s < toDateTime(%d)", col, *to)
	}
	return q
}
func (s Span) timeFilter() string {
	col := "t"
	if s.IsRaw() {
		col = "ts"
	}
	return spanTimeFilter(col, s.From, s.To)
}
func (s Span) Source(filter string) string {
	if s.IsRaw() {
		return "SELECT ts AS t, cluster_id, namespace, workload, metric, pod, cityHash64(labels) AS series, labels,\n                        value AS v_min, value AS v_max, value AS v_sum, toUInt64(1) AS n, (ts, value) AS v_last\n                 FROM k8s_samples WHERE " + s.timeFilter() + filter
	}
	return "SELECT t, cluster_id, namespace, workload, metric, pod, series, labels, v_min, v_max, v_sum, n, v_last\n                 FROM " + s.Tier.Table() + " WHERE " + s.timeFilter() + filter
}
func Bucket(col string, step uint32) string       { return BucketExpr(col, int64(max(step, 1))) }
func ParseWindow(s string) (time.Duration, error) { return k8s.ParseMonitorWindow(s) }
func IdentOK(s string) bool                       { return k8s.MonitorIdentOK(s) }
func AlignStep(step uint32) uint32 {
	var grain uint32
	switch {
	case step >= 3600:
		grain = 3600
	case step >= 300:
		grain = 300
	case step >= 60:
		grain = 60
	default:
		return max(step, 10)
	}
	n := step / grain
	if step%grain != 0 {
		n++
	}
	return n * grain
}
func ChartStep(step uint32, window int64) uint32 {
	if window >= 86400 {
		return AlignStep(max(step, 3600))
	}
	if window >= MinBuckets*60 {
		return AlignStep(max(step, 60))
	}
	return AlignStep(step)
}
func WideStep(step uint32, window int64) uint32 {
	return ChartStep(max(step, 60), max(window, MinBuckets*60))
}

type Level uint8

const (
	WorkloadLevel Level = iota
	PodLevel
)

func (l Level) Cols() string {
	if l == PodLevel {
		return "cluster_id, namespace, workload, pod"
	}
	return "cluster_id, namespace, workload"
}

type WSpan struct {
	Tier WideTier
	From int64
	To   *int64
	Secs int64
}

func PlanWSpan(now, back, until int64, step *uint32) WSpan {
	back = max(back, 1)
	until = max(0, min(until, back-1))
	width := back - until
	stepOK := func(g int64) bool { return step == nil || int64(*step)%g == 0 }
	holds := func(days uint32) bool { return back <= int64(days)*86400 }
	for i := len(WideTiers) - 1; i >= 0; i-- {
		w := WideTiers[i]
		if w.Grain*MinBuckets <= width && stepOK(w.Grain) && holds(w.KeepDays) {
			return WSpanOn(w, now, back, until)
		}
	}
	for _, w := range WideTiers {
		if stepOK(w.Grain) && holds(w.KeepDays) {
			return WSpanOn(w, now, back, until)
		}
	}
	return WSpanOn(Wide1H, now, back, until)
}
func WSpanOn(tier WideTier, now, back, until int64) WSpan {
	from, to := unixBounds(tier.Grain, now, back, until)
	return WSpanBetween(tier, from, to, now)
}
func WSpanBetween(tier WideTier, from int64, to *int64, now int64) WSpan {
	var end *int64
	if to != nil {
		v := *to
		end = &v
	}
	return WSpan{tier, from, end, boundSeconds(from, to, now)}
}
func PlanTotal(now, back, until int64) []WSpan {
	base := PlanWSpan(now, back, until, nil)
	coarse := Wide5M
	if base.Tier != Wide1M || back > int64(coarse.KeepDays)*86400 {
		return []WSpan{base}
	}
	g := coarse.Grain
	end := now
	if base.To != nil {
		end = *base.To
	}
	midFrom := divEuclid(base.From+g-1, g) * g
	midTo := divEuclid(end, g) * g
	if midTo-midFrom < 2*g {
		return []WSpan{base}
	}
	parts := []WSpan{}
	if base.From < midFrom {
		parts = append(parts, WSpanBetween(base.Tier, base.From, &midFrom, now))
	}
	parts = append(parts, WSpanBetween(coarse, midFrom, &midTo, now))
	if base.To == nil || midTo < end {
		parts = append(parts, WSpanBetween(base.Tier, midTo, base.To, now))
	}
	return parts
}
func (s WSpan) Table(level Level) string {
	if level == PodLevel {
		return s.Tier.PodTable
	}
	return s.Tier.WLTable
}
func (s WSpan) Closed(now int64) bool {
	return s.To != nil && *s.To <= divEuclid(now, s.Tier.Grain)*s.Tier.Grain
}
func (s WSpan) timeFilter() string { return spanTimeFilter("t", s.From, s.To) }
func PartsSecs(parts []WSpan, now int64) int64 {
	if len(parts) == 0 {
		return 1
	}
	return boundSeconds(parts[0].From, parts[len(parts)-1].To, now)
}
