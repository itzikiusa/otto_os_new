package monitor

// Source: monitor/queries.rs Totals, p95_from_buckets, query_span and
// wide_totals. QueryService borrows the host's actual usage sink and the
// profile-shared dashboard cache; it does not manufacture offline rows.
import (
	"context"
	"math"
	"otto/internal/core"
	"otto/internal/k8s"
	"sort"
	"sync"
	"time"
)

type BucketDelta struct {
	LE    string
	Delta float64
}

func sourceF64Max(a, b float64) float64 {
	if math.IsNaN(a) {
		return b
	}
	if math.IsNaN(b) {
		return a
	}
	return math.Max(a, b)
}
func P95FromBuckets(rows []BucketDelta) *float64 {
	type bound struct{ le, delta float64 }
	b := []bound{}
	for _, r := range rows {
		if p := parseRustFloat(r.LE); p != nil {
			b = append(b, bound{*p, r.Delta})
		}
	}
	if len(b) == 0 {
		return nil
	}
	sort.SliceStable(b, func(i, j int) bool { return b[i].le < b[j].le })
	total := 0.0
	for _, r := range b {
		total = sourceF64Max(total, r.delta)
	}
	if total <= 0 {
		return nil
	}
	target := .95 * total
	prevBound, prevCount := 0.0, 0.0
	for _, r := range b {
		if r.delta >= target {
			if math.IsInf(r.le, 0) {
				p := prevBound * 1000
				return &p
			}
			span := r.delta - prevCount
			frac := 1.0
			if span > 0 {
				frac = (target - prevCount) / span
			}
			p := (prevBound + (r.le-prevBound)*frac) * 1000
			return &p
		}
		prevBound, prevCount = r.le, r.delta
	}
	last := b[len(b)-1].le
	if math.IsInf(last, 0) {
		p := prevBound * 1000
		return &p
	}
	p := last * 1000
	return &p
}
func queryNumber(v any) float64 {
	if p := numberValue(v); p != nil {
		return *p
	}
	if s, ok := v.(string); ok {
		if p := parseRustFloat(s); p != nil {
			return *p
		}
	}
	return 0
}

type Totals struct {
	N, Pods, MemN, MemSum, MemMax, MemLastTS, MemLast, Req, Err, LatSum, LatCnt float64
	Hist                                                                        map[string]float64
}

func TotalsFromRow(raw any) Totals {
	r, _ := raw.(map[string]any)
	n := func(k string) float64 { return queryNumber(r[k]) }
	hist := map[string]float64{}
	if values, ok := r["hist"].(map[string]any); ok {
		for k, v := range values {
			hist[k] = queryNumber(v)
		}
	}
	return Totals{n("n"), n("pods"), n("mem_n"), n("mem_sum"), n("mem_max"), n("last_mem_ts"), n("last_mem"), n("req"), n("err"), n("lat_sum"), n("lat_cnt"), hist}
}
func (t *Totals) Merge(o Totals) {
	t.N += o.N
	t.Pods = sourceF64Max(t.Pods, o.Pods)
	t.MemN += o.MemN
	t.MemSum += o.MemSum
	t.MemMax = sourceF64Max(t.MemMax, o.MemMax)
	if o.MemLastTS > t.MemLastTS {
		t.MemLastTS = o.MemLastTS
		t.MemLast = o.MemLast
	}
	t.Req += o.Req
	t.Err += o.Err
	t.LatSum += o.LatSum
	t.LatCnt += o.LatCnt
	if t.Hist == nil {
		t.Hist = map[string]float64{}
	}
	for le, v := range o.Hist {
		t.Hist[le] += v
	}
}
func (t Totals) MemAvgPerPod() float64 {
	if t.MemN > 0 {
		return t.MemSum / t.MemN
	}
	return 0
}
func (t Totals) Latency() (string, float64) {
	keys := make([]string, 0, len(t.Hist))
	for k := range t.Hist {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	rows := make([]BucketDelta, 0, len(keys))
	for _, k := range keys {
		rows = append(rows, BucketDelta{k, t.Hist[k]})
	}
	if p := P95FromBuckets(rows); p != nil {
		return "p95", *p
	}
	if t.LatCnt > 0 {
		ms := 1000 * t.LatSum / t.LatCnt
		if ms > 0 {
			return "avg", ms
		}
	}
	return "", 0
}

type RowKey [4]string

// The returned totals map uses source tuple identities. Consumers must sort
// RowKeys lexicographically when materializing source BTreeMap iteration.
type QueryService struct {
	sink  k8s.MonitorSink
	cache *DashboardCache
}

func NewQueryService(sink k8s.MonitorSink, cache *DashboardCache) *QueryService {
	if cache == nil {
		panic("Kubernetes query service requires shared dashboard cache")
	}
	return &QueryService{sink, cache}
}
func (s *QueryService) QuerySpan(ctx context.Context, span WSpan, now int64, sql string) ([]any, error) {
	if s.sink == nil {
		return nil, core.Error{Kind: core.Internal, Detail: "Kubernetes monitoring sink is not configured"}
	}
	if !span.Closed(now) {
		return s.sink.QueryRows(ctx, sql)
	}
	if cached, ok := s.cache.GetClosed(sql); ok {
		if rows, ok := cached.([]any); ok {
			return rows, nil
		}
	}
	rows, e := s.sink.QueryRows(ctx, sql)
	if e != nil {
		return nil, e
	}
	g := span.Tier.Grain
	ttl := max((divEuclid(now, g)+1)*g-now, 1)
	s.cache.PutClosed(sql, rows, time.Duration(ttl)*time.Second)
	return rows, nil
}
func (s *QueryService) WideTotals(ctx context.Context, parts []WSpan, now int64, src, group Level, filter string) (map[RowKey]Totals, error) {
	type result struct {
		rows []any
		err  error
	}
	results := make([]result, len(parts))
	var wg sync.WaitGroup
	for i, p := range parts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i].rows, results[i].err = s.QuerySpan(ctx, p, now, WideTotalsIn(p, src, group, filter))
		}()
	}
	wg.Wait()
	out := map[RowKey]Totals{}
	for _, r := range results {
		if r.err != nil {
			return nil, r.err
		}
		for _, row := range r.rows {
			st := func(k string) string { v, _ := rowString(row, k); return v }
			key := RowKey{st("cluster_id"), st("namespace"), st("workload"), ""}
			if group == PodLevel {
				key[3] = st("pod")
			}
			total := out[key]
			total.Merge(TotalsFromRow(row))
			out[key] = total
		}
	}
	return out, nil
}
