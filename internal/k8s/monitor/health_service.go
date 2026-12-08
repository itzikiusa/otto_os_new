package monitor

// Source: monitor/health.rs. Latest pod gauges and required current totals
// fail the request; optional baseline reads degrade to empty, as in source.
import (
	"context"
	"encoding/json"
	"math"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/k8s"
	"sort"
	"strings"
	"sync"
	"time"
)

type HealthService struct {
	sink    k8s.MonitorSink
	queries *QueryService
	now     func() chronotime.Time
}

func NewHealthService(sink k8s.MonitorSink, cache *DashboardCache, now func() chronotime.Time) *HealthService {
	if now == nil {
		now = chronotime.Now
	}
	return &HealthService{sink, NewQueryService(sink, cache), now}
}
func sortedTotalKeys(totals map[RowKey]Totals) []RowKey {
	keys := make([]RowKey, 0, len(totals))
	for k := range totals {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		for n := 0; n < 4; n++ {
			if keys[i][n] != keys[j][n] {
				return keys[i][n] < keys[j][n]
			}
		}
		return false
	})
	return keys
}
func healthU32(v float64) uint32 {
	if math.IsNaN(v) || v <= 0 {
		return 0
	}
	if v >= math.MaxUint32 {
		return math.MaxUint32
	}
	return uint32(v)
}
func healthI64(v float64) int64 {
	if math.IsNaN(v) {
		return 0
	}
	if v >= float64(math.MaxInt64) {
		return math.MaxInt64
	}
	if v <= float64(math.MinInt64) {
		return math.MinInt64
	}
	return int64(v)
}
func (s *HealthService) WorkloadStats(ctx context.Context, cluster string, snapshot Snapshot, ns *string, window time.Duration) ([]WorkloadStat, error) {
	if s.sink == nil {
		return nil, core.Error{Kind: core.Internal, Detail: "Kubernetes monitoring sink is not configured"}
	}
	secs := int64(window / time.Second)
	stats := seedWorkloadStats(snapshot, ns, s.now)
	now := s.now().Unix()
	filter := " AND cluster_id = " + SQLStr(cluster) + optionalFilter("namespace", ns)
	partsNow := PlanTotal(now, secs, 0)
	partsThen := PlanTotal(now, secs+86400, secs)
	partsMem := PlanTotal(now, secs+latestSeconds, max(secs-latestSeconds, 1))
	secsNow, secsThen := PartsSecs(partsNow, now), PartsSecs(partsThen, now)
	var memRows, restartRows []any
	var nowT, thenT, memThen map[RowKey]Totals
	var memErr, restartErr, nowErr error
	var wg sync.WaitGroup
	wg.Add(5)
	go func() {
		defer wg.Done()
		memRows, memErr = s.sink.QueryRows(ctx, LatestMemorySQL([]string{cluster}, ns, latestSeconds))
	}()
	go func() {
		defer wg.Done()
		restartRows, restartErr = s.sink.QueryRows(ctx, RestartCountsSQL([]string{cluster}, ns, window))
	}()
	go func() {
		defer wg.Done()
		nowT, nowErr = s.queries.WideTotals(ctx, partsNow, now, WorkloadLevel, WorkloadLevel, filter)
	}()
	go func() {
		defer wg.Done()
		thenT, _ = s.queries.WideTotals(ctx, partsThen, now, WorkloadLevel, WorkloadLevel, filter)
	}()
	go func() {
		defer wg.Done()
		if secs > latestSeconds {
			memThen, _ = s.queries.WideTotals(ctx, partsMem, now, WorkloadLevel, WorkloadLevel, filter)
		}
	}()
	wg.Wait()
	for _, e := range []error{memErr, restartErr, nowErr} {
		if e != nil {
			return nil, e
		}
	}
	thenAvg := map[string]float64{}
	for _, k := range sortedTotalKeys(memThen) {
		thenAvg[healthKey(k[1], k[2])] = memThen[k].MemAvgPerPod()
	}
	for _, r := range memRows {
		ns, _ := rowString(r, "namespace")
		wl, _ := rowString(r, "workload")
		if st := stats[healthKey(ns, wl)]; st != nil {
			m, _ := r.(map[string]any)
			mem := queryNumber(m["mem"])
			st.MemBytes += mem
			pod, _ := rowString(r, "pod")
			for i := range st.PodsDetail {
				p := &st.PodsDetail[i]
				if p.Pod == pod {
					p.MemBytes = mem
					if p.MemLimit > 0 {
						p.MemPct = 100 * mem / p.MemLimit
					}
					break
				}
			}
		}
	}
	for k, st := range stats {
		sampled := []*PodStat{}
		for i := range st.PodsDetail {
			p := &st.PodsDetail[i]
			if p.MemBytes > 0 {
				sampled = append(sampled, p)
			}
		}
		st.MemSampled = uint32(len(sampled))
		if len(sampled) > 0 {
			var total float64
			top := sampled[0]
			for _, p := range sampled {
				total += p.MemBytes
				if p.MemBytes >= top.MemBytes {
					top = p
				}
				st.MemPct = sourceF64Max(st.MemPct, p.MemPct)
			}
			st.MemAvg = total / float64(len(sampled))
			st.MemMax = top.MemBytes
			st.MemMaxPod = top.Pod
			if st.MemPct == 0 && st.MemLimit > 0 {
				st.MemPct = 100 * st.MemBytes / st.MemLimit
			}
		}
		if then, ok := thenAvg[k]; ok && then > 0 && st.MemAvg > 0 {
			trend := 100 * (st.MemAvg - then) / then
			st.MemTrendPct = &trend
		}
	}
	for _, k := range sortedTotalKeys(nowT) {
		t := nowT[k]
		if st := stats[healthKey(k[1], k[2])]; st != nil {
			st.RPS = t.Req / float64(secsNow)
			if t.Req > 0 {
				st.ErrPct = 100 * t.Err / t.Req
			}
			kind, ms := t.Latency()
			if kind != "" {
				st.LatencyKind = kind
				st.LatencyMS = ms
			}
		}
	}
	for _, k := range sortedTotalKeys(thenT) {
		t := thenT[k]
		if st := stats[healthKey(k[1], k[2])]; st != nil {
			st.RPSBaseline = t.Req / float64(secsThen)
			if t.Req > 0 {
				st.ErrPctBaseline = 100 * t.Err / t.Req
			}
			kind, ms := t.Latency()
			if kind != "" && (st.LatencyKind == "" || st.LatencyKind == kind) {
				st.LatencyKind = kind
				st.LatencyBaselineMS = ms
			}
		}
	}
	for _, r := range restartRows {
		ns, _ := rowString(r, "namespace")
		wl, _ := rowString(r, "workload")
		pod, _ := rowString(r, "pod")
		class, _ := rowString(r, "class")
		kind, _ := rowString(r, "kind")
		m, _ := r.(map[string]any)
		n := healthU32(queryNumber(m["n"]))
		if st := stats[healthKey(ns, wl)]; st != nil {
			switch kind {
			case "restart":
				st.Restarts.bump(class, n)
				for i := range st.PodsDetail {
					if st.PodsDetail[i].Pod == pod {
						st.PodsDetail[i].Restarts.bump(class, n)
						break
					}
				}
			case "churn":
				if class == "planned" || class == "completed" {
					st.ChurnPlanned += n
				} else {
					st.ChurnUnknown += n
				}
			}
		}
	}
	out := make([]WorkloadStat, 0, len(stats))
	for _, k := range sortedKeys(stats) {
		out = append(out, *stats[k])
	}
	return out, nil
}

// HealthDigest preserves source serde_json::Value f64 serialization, including
// nonfinite->null; Go's default encoder would reject those values.
type HealthDigest map[string]any

func (d HealthDigest) MarshalJSON() ([]byte, error) {
	var normalize func(any) any
	normalize = func(v any) any {
		switch x := v.(type) {
		case float64:
			return healthFloat64(x)
		case map[string]any:
			m := map[string]any{}
			for k, v := range x {
				m[k] = normalize(v)
			}
			return m
		case []any:
			a := make([]any, len(x))
			for i, v := range x {
				a[i] = normalize(v)
			}
			return a
		default:
			return v
		}
	}
	return json.Marshal(normalize(map[string]any(d)))
}
func (s *HealthService) Health(ctx context.Context, cluster k8s.Cluster, status k8s.MonitorStatusRow, snapshot Snapshot, enabled bool, window time.Duration, windowLabel string) (HealthDigest, error) {
	stats, e := s.WorkloadStats(ctx, cluster.ID, snapshot, nil, window)
	if e != nil {
		return nil, e
	}
	mem, errRates, lat := Outliers(stats)
	restarts := map[string]any{}
	for _, class := range []string{"oom", "crash", "probe", "unknown"} {
		restarts[class] = []any{}
	}
	type churnKey struct{ wl, class string }
	type churnValue struct {
		n  uint32
		by string
	}
	churn := map[churnKey]churnValue{}
	deployments := []any{}
	recent, e := s.sink.QueryRows(ctx, RecentRestartsSQL(cluster.ID, window, 500))
	if e != nil {
		return nil, e
	}
	for _, r := range recent {
		st := func(k string) string { v, _ := rowString(r, k); return v }
		kind, class := st("kind"), st("class")
		if kind == "version" {
			from, to, ok := strings.Cut(st("reason"), " → ")
			if !ok {
				from = ""
				to = st("reason")
			}
			if len(deployments) < HealthListCap {
				deployments = append(deployments, map[string]any{"namespace": st("namespace"), "workload": st("workload"), "from": from, "to": to, "at": st("ts")})
			}
			continue
		}
		if kind == "restart" {
			pod := st("pod")
			limit := int64(0)
			if p, ok := snapshot[SnapKey(st("namespace"), pod)]; ok {
				limit = p.MemLimit
			}
			m, _ := r.(map[string]any)
			item := map[string]any{"workload": st("workload"), "pod": pod, "container": st("container"), "at": st("ts"), "reason": st("reason"), "exit_code": healthI64(queryNumber(m["exit_code"]))}
			if class == "oom" {
				label := "none"
				if limit > 0 {
					label = HumanBytes(float64(limit))
				}
				item["mem_limit"] = label
			}
			list, _ := restarts[class].([]any)
			if list == nil {
				list = []any{}
			}
			if len(list) < HealthListCap {
				list = append(list, item)
			}
			restarts[class] = list
		} else if kind == "churn" {
			by := ""
			if detail, e := decodeValue([]byte(st("detail"))); e == nil {
				by, _ = rowString(detail, "planned_by")
			}
			key := churnKey{st("workload"), class}
			v, ok := churn[key]
			if !ok {
				v.by = by
			}
			v.n++
			churn[key] = v
		}
	}
	churnKeys := make([]churnKey, 0, len(churn))
	for k := range churn {
		churnKeys = append(churnKeys, k)
	}
	sort.Slice(churnKeys, func(i, j int) bool {
		a, b := churnKeys[i], churnKeys[j]
		if a.wl != b.wl {
			return a.wl < b.wl
		}
		return a.class < b.class
	})
	churnList := []any{}
	for _, k := range churnKeys[:min(len(churnKeys), HealthListCap)] {
		v := churn[k]
		churnList = append(churnList, map[string]any{"workload": k.wl, "class": k.class, "pods": v.n, "by": v.by})
	}
	drift := []any{}
	var unplanned uint32
	for _, st := range stats {
		unplanned += st.Restarts.Total()
		if len(st.Versions) > 1 && len(drift) < HealthListCap {
			drift = append(drift, map[string]any{"namespace": st.Namespace, "workload": st.Workload, "versions": st.Versions})
		}
	}
	return HealthDigest{"cluster": cluster.Name, "cluster_id": cluster.ID, "environment": cluster.Environment, "window": windowLabel, "collected_at": status.LastCycleAt,
		"collector": map[string]any{"enabled": enabled, "ok": status.LastOKAt != nil && status.LastError == "", "last_ok_at": status.LastOKAt, "error": status.LastError, "transport": status.TransportUsed, "metrics_server": status.MetricsServer, "pods_seen": status.PodsSeen, "pods_scraped": status.PodsScraped, "pods_failed": status.PodsFailed, "cycle_ms": status.CycleMS},
		"pods":      PodCounts(snapshot), "unplanned_restarts": unplanned, "restarts": restarts, "churn": churnList, "deployments": deployments, "memory_outliers": mem, "error_rate": errRates, "latency": lat, "drift": drift,
		"thresholds": map[string]any{"mem_pct": MemPctThreshold, "mem_trend_pct": MemTrendPctThreshold, "err_mult": ErrMultiplier, "err_min_pct": ErrMinPct, "p95_mult": P95Multiplier}}, nil
}
