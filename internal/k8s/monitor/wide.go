package monitor

// Source: otto-k8s/src/monitor/wide.rs. One wide row per pod/cycle;
// cumulative exporter counters become reset-aware increments before storage.
import (
	"encoding/json"
	"math"
	"otto/internal/chronotime"
	"otto/internal/k8s"
	"sort"
	"strings"
	"sync"
)

type Counters struct {
	last   map[string]float64
	Seeded bool
}

func (c *Counters) Increment(key string, v float64) float64 {
	if c.last == nil {
		c.last = map[string]float64{}
	}
	inc := 0.0
	if p, ok := c.last[key]; ok {
		if v >= p {
			inc = v - p
		} else {
			inc = v
		}
	}
	c.last[key] = v
	return inc
}
func (c *Counters) Seed(key string, v float64) {
	if c.last == nil {
		c.last = map[string]float64{}
	}
	if _, ok := c.last[key]; !ok {
		c.last[key] = v
	}
}
func (c *Counters) RetainPods(live map[string]bool) {
	for k := range c.last {
		pod, _, ok := strings.Cut(k, "\x1f")
		if !ok || !live[pod] {
			delete(c.last, k)
		}
	}
}
func (c *Counters) Len() int      { return len(c.last) }
func (c *Counters) IsEmpty() bool { return len(c.last) == 0 }

// CounterState is owned by one daemon profile and shared by its collector loop
// and run-now endpoint. A single lock matches source with_counters atomicity.
// Callbacks must not re-enter this state or retain the borrowed Counters.
type CounterState struct {
	mu       sync.Mutex
	clusters map[string]*Counters
}

func NewCounterState() *CounterState { return &CounterState{clusters: map[string]*Counters{}} }
func (s *CounterState) WithCounters(cluster string, fn func(*Counters)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.clusters == nil {
		s.clusters = map[string]*Counters{}
	}
	c := s.clusters[cluster]
	if c == nil {
		c = &Counters{}
		s.clusters[cluster] = c
	}
	fn(c)
}
func SeriesKey(ns, pod, metric string, labels map[string]string) string {
	var b strings.Builder
	b.WriteString(ns)
	b.WriteByte('/')
	b.WriteString(pod)
	b.WriteByte(31)
	b.WriteString(metric)
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		b.WriteByte(31)
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(labels[k])
	}
	return b.String()
}
func IsWideCounter(metric string) bool {
	return contains(RequestCounters, metric) || contains(LatencyBuckets, metric) || contains(LatencySums, metric) || contains(LatencyCounts, metric)
}

// SQLStr is the source ClickHouse literal escape (not a generic SQL dialect).
func SQLStr(s string) string {
	return k8s.MonitorSQLString(s)
}
func inList(values []string) string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = SQLStr(v)
	}
	return strings.Join(out, ", ")
}
func SeedSQL(cluster string) string {
	metrics := []string{}
	for _, set := range [][]string{RequestCounters, LatencyBuckets, LatencySums, LatencyCounts} {
		for _, m := range set {
			if !contains(metrics, m) {
				metrics = append(metrics, m)
			}
		}
	}
	return "SELECT namespace, pod, metric, labels, argMax(last_value, last_ts) AS v\n         FROM k8s_latest\n         WHERE cluster_id = " + SQLStr(cluster) + " AND metric IN (" + inList(metrics) + ") AND last_ts >= now() - INTERVAL 15 MINUTE\n         GROUP BY namespace, pod, metric, labels"
}
func SeedFromRows(c *Counters, rows []any) {
	for _, raw := range rows {
		r, _ := raw.(map[string]any)
		st := func(k string) string { s, _ := r[k].(string); return s }
		labels := map[string]string{}
		if obj, ok := r["labels"].(map[string]any); ok {
			for k, v := range obj {
				s, _ := v.(string)
				labels[k] = s
			}
		}
		var value float64
		var ok bool
		switch v := r["v"].(type) {
		case float64:
			value = v
			ok = true
		case json.Number:
			var e error
			value, e = v.Float64()
			ok = e == nil
		case string:
			if p := parseRustFloat(v); p != nil {
				value = *p
				ok = true
			}
		}
		if ok {
			c.Seed(SeriesKey(st("namespace"), st("pod"), st("metric"), labels), value)
		}
	}
}
func CodeOf(labels map[string]string) string {
	for _, k := range []string{"code", "status", "status_code"} {
		if v := labels[k]; v != "" {
			return v
		}
	}
	return ""
}

type PodRow struct {
	Mem                      float64
	HasMem                   bool
	Req, Err, LatSum, LatCnt float64
	Hist                     map[string]float64
	HasCounters              bool
}

func FoldPodRow(c *Counters, pod PodSnap, samples []Sample) PodRow {
	row := PodRow{Hist: map[string]float64{}}
	best := -1
	for _, s := range samples {
		rank := -1
		for i, m := range MemoryGauges {
			if m == s.Metric {
				rank = i
				break
			}
		}
		if rank >= 0 {
			if best == rank {
				row.Mem += s.Value
			} else if best < 0 || rank < best {
				best = rank
				row.Mem = s.Value
			}
			continue
		}
		if !IsWideCounter(s.Metric) || math.IsNaN(s.Value) || math.IsInf(s.Value, 0) {
			continue
		}
		row.HasCounters = true
		inc := c.Increment(SeriesKey(pod.Namespace, pod.Name, s.Metric, s.Labels), s.Value)
		if contains(RequestCounters, s.Metric) {
			row.Req += inc
			if strings.HasPrefix(CodeOf(s.Labels), "5") {
				row.Err += inc
			}
		}
		if contains(LatencySums, s.Metric) {
			row.LatSum += inc
		}
		if contains(LatencyCounts, s.Metric) {
			row.LatCnt += inc
		}
		if contains(LatencyBuckets, s.Metric) {
			if le := s.Labels["le"]; le != "" {
				row.Hist[le] += inc
			}
		}
	}
	row.HasMem = best >= 0
	return row
}
func RowNDJSON(cluster string, at chronotime.Time, pod PodSnap, row PodRow) string {
	// RFC3339 preserves chrono's leap second; remove only fractional precision.
	stamp := strings.TrimSuffix(at.RFC3339(), "+00:00")
	if dot := strings.IndexByte(stamp, '.'); dot >= 0 {
		stamp = stamp[:dot]
	}
	stamp += "Z"
	hist := map[string]any{}
	for k, v := range row.Hist {
		hist[k] = v
	}
	hasMem := json.Number("0")
	if row.HasMem {
		hasMem = "1"
	}
	return valueText(map[string]any{"ts": stamp, "cluster_id": cluster, "namespace": pod.Namespace, "workload": pod.Workload, "pod": pod.Name, "mem": row.Mem, "has_mem": hasMem, "req": row.Req, "err": row.Err, "lat_sum": row.LatSum, "lat_cnt": row.LatCnt, "hist": hist}) + "\n"
}
func (s *CounterState) CycleNDJSON(cluster string, at chronotime.Time, pods Snapshot, samples map[string][]Sample) string {
	var out strings.Builder
	s.WithCounters(cluster, func(c *Counters) {
		keys := make([]string, 0, len(pods))
		for k := range pods {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		live := map[string]bool{}
		for _, key := range keys {
			p := pods[key]
			live[p.Namespace+"/"+p.Name] = true
			if smp, ok := samples[key]; ok {
				r := FoldPodRow(c, p, smp)
				if r.HasMem || r.HasCounters {
					out.WriteString(RowNDJSON(cluster, at, p, r))
				}
			}
		}
		c.RetainPods(live)
	})
	return out.String()
}
