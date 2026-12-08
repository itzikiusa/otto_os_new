package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/k8s"
	"sort"
	"strconv"
	"strings"
	"time"
)

func HealthBadge(enabled bool, status *k8s.MonitorStatusRow, stats []WorkloadStat, pods map[string]any) string {
	if !enabled {
		return "off"
	}
	if status == nil {
		return "unknown"
	}
	if status.LastOKAt == nil {
		if status.LastError == "" {
			return "unknown"
		}
		return "degraded"
	}
	unplanned, oomCrash := uint32(0), uint32(0)
	for _, st := range stats {
		unplanned += st.Restarts.Total()
		oomCrash += st.Restarts.OOM + st.Restarts.Crash
	}
	mem, err, lat := Outliers(stats)
	if jsonU64(pods["crashloop"]) > 0 || jsonU64(pods["failed"]) > 0 || oomCrash > 0 && len(err) > 0 {
		return "incident"
	}
	scrapeFail := status.PodsFailed > 0 && status.PodsFailed*5 >= max(status.PodsScraped+status.PodsFailed, 1)
	if unplanned > 0 || len(mem) > 0 || len(err) > 0 || len(lat) > 0 || scrapeFail {
		return "degraded"
	}
	return "healthy"
}
func PodsJSON(snap Snapshot) map[string]any {
	running, pending, failed, crashloop := uint64(0), uint64(0), uint64(0), uint64(0)
	for _, p := range snap {
		switch p.Phase {
		case "Running":
			running++
		case "Pending":
			pending++
		case "Failed":
			failed++
		}
		for _, c := range p.Containers {
			if c.WaitingReason == "CrashLoopBackOff" {
				crashloop++
				break
			}
		}
	}
	return map[string]any{"running": running, "pending": pending, "failed": failed, "crashloop": crashloop, "total": len(snap)}
}
func ScopeWorkloads(v HealthDigest, scope NSScope) HealthDigest {
	if scope.Kind == NSAll {
		return v
	}
	out := cloneDashboardValue(v).(HealthDigest)
	if rows, ok := out["workloads"].([]any); ok {
		kept := []any{}
		for _, row := range rows {
			m, _ := row.(map[string]any)
			ns, _ := m["namespace"].(string)
			if scope.Allows(ns) {
				kept = append(kept, row)
			}
		}
		out["workloads"] = kept
	}
	switch rows := out["namespaces"].(type) {
	case []string:
		kept := []string{}
		for _, ns := range rows {
			if scope.Allows(ns) {
				kept = append(kept, ns)
			}
		}
		out["namespaces"] = kept
	case []any:
		kept := []any{}
		for _, ns := range rows {
			s, _ := ns.(string)
			if scope.Allows(s) {
				kept = append(kept, ns)
			}
		}
		out["namespaces"] = kept
	}
	if status, ok := out["status"].(map[string]any); ok {
		for _, key := range []string{"pods_seen", "pods_scraped", "pods_failed", "cycle_ms"} {
			if _, exists := status[key]; exists {
				status[key] = 0
			}
		}
		if _, exists := status["last_error"]; exists {
			status["last_error"] = ""
		}
		if ms, exists := status["metrics_server"]; exists {
			head := "unknown"
			if text, ok := ms.(string); ok {
				head = strings.TrimSpace(strings.SplitN(text, ":", 2)[0])
			}
			status["metrics_server"] = head
		}
		status["restricted"] = true
	}
	return out
}
func (s *DashboardService) Overview(ctx context.Context, user identity.User, q WindowQuery) ([]HealthDigest, error) {
	label := queryText(q.Window, "24h")
	window, e := ParseWindow(label)
	if e != nil {
		return nil, e
	}
	ev, e := s.security.LoadEvaluator(ctx, user)
	if e != nil {
		return nil, e
	}
	clusters, e := s.clusters.List(ctx)
	if e != nil {
		return nil, e
	}
	type visibleCluster struct {
		cluster k8s.Cluster
		full    bool
	}
	visible := []visibleCluster{}
	for _, c := range clusters {
		scope, e := MetricsScopeWith(ctx, ev, c.ID)
		if e != nil {
			return nil, e
		}
		if scope != nil {
			visible = append(visible, visibleCluster{c, scope.Kind == NSAll})
		}
	}
	type result struct {
		v HealthDigest
		e error
	}
	rows := bufferedMap(visible, 4, func(c visibleCluster) result {
		v, e := s.overviewRow(ctx, c.cluster, label, window, !c.full)
		return result{v, e}
	})
	out := make([]HealthDigest, 0, len(rows))
	for _, r := range rows {
		if r.e != nil {
			return nil, r.e
		}
		out = append(out, r.v)
	}
	return out, nil
}
func clusterIdentity(c k8s.Cluster) map[string]any {
	return map[string]any{"id": c.ID, "name": c.Name, "environment": c.Environment, "color": c.Color}
}
func (s *DashboardService) overviewRow(ctx context.Context, c k8s.Cluster, label string, window time.Duration, restricted bool) (HealthDigest, error) {
	row, e := s.repo.GetConfig(ctx, c.ID)
	if e != nil {
		return nil, e
	}
	cfg := DefaultConfig()
	if row != nil {
		cfg = FromRow(*row)
	}
	if restricted {
		return HealthDigest{"cluster": clusterIdentity(c), "enabled": cfg.Enabled, "interval_secs": cfg.IntervalSecs, "status": nil, "health": "unknown", "window": label, "pods": map[string]any{"running": 0, "pending": 0, "failed": 0, "crashloop": 0, "total": 0}, "restarts": RestartCounts{}, "churn": 0, "mem": map[string]any{"used": 0.0, "limit": 0.0, "pct": 0.0}, "rps": 0.0, "err_pct": 0.0, "drift": []any{}, "workloads": 0, "restricted": true}, nil
	}
	status, e := s.repo.GetStatusMeta(ctx, c.ID)
	if e != nil {
		return nil, e
	}
	return s.cachedCycle(ctx, "ov:"+c.ID+":"+label, cycleKey(status), func() (HealthDigest, error) {
		snap := s.snapshot(ctx, c.ID, status)
		pods := PodsJSON(snap)
		stats := []WorkloadStat{}
		if s.o.Sink != nil && s.o.Sink.Available() && cfg.Enabled && status != nil {
			if st, e := s.health.WorkloadStats(ctx, c.ID, snap, nil, window); e == nil {
				stats = st
			}
		}
		restarts := RestartCounts{}
		churn := uint32(0)
		memUsed, memLimit, rps, errRPS := 0.0, 0.0, 0.0, 0.0
		drift := []any{}
		for _, st := range stats {
			restarts.OOM += st.Restarts.OOM
			restarts.Crash += st.Restarts.Crash
			restarts.Probe += st.Restarts.Probe
			restarts.Unknown += st.Restarts.Unknown
			churn += st.ChurnPlanned
			memUsed += st.MemBytes
			memLimit += st.MemLimit
			rps += st.RPS
			errRPS += st.RPS * st.ErrPct / 100
			if len(st.Versions) > 1 {
				drift = append(drift, map[string]any{"workload": st.Workload, "versions": st.Versions})
			}
		}
		memPct, errPct := 0.0, 0.0
		if memLimit > 0 {
			memPct = 100 * memUsed / memLimit
		}
		if rps > 0 {
			errPct = 100 * errRPS / rps
		}
		return HealthDigest{"cluster": clusterIdentity(c), "enabled": cfg.Enabled, "interval_secs": cfg.IntervalSecs, "status": jsonObject(status), "health": HealthBadge(cfg.Enabled, status, stats, pods), "window": label, "pods": pods, "restarts": jsonObject(restarts), "churn": churn, "mem": map[string]any{"used": memUsed, "limit": memLimit, "pct": memPct}, "rps": rps, "err_pct": errPct, "drift": drift, "workloads": len(stats)}, nil
	})
}
func (s *DashboardService) Workloads(ctx context.Context, user identity.User, id string, q WindowQuery) (HealthDigest, error) {
	scope, e := RequireMetrics(ctx, s.o.Store, user, id, q.NS)
	if e != nil {
		return nil, e
	}
	label := queryText(q.Window, "1h")
	window, e := ParseWindow(label)
	if e != nil {
		return nil, e
	}
	if e = checkIdent("ns", q.NS); e != nil {
		return nil, e
	}
	c, cfg, status, e := s.load(ctx, id)
	if e != nil {
		return nil, e
	}
	key := "wl:" + c.ID + ":" + label + ":" + queryText(q.NS, "")
	v, e := s.cachedCycle(ctx, key, cycleKey(status), func() (HealthDigest, error) {
		if e := s.available(); e != nil {
			return nil, e
		}
		snap := s.snapshot(ctx, id, status)
		namespaces := map[string]bool{}
		for _, p := range snap {
			namespaces[p.Namespace] = true
		}
		ns := q.NS
		if ns != nil && *ns == "" {
			ns = nil
		}
		stats, e := s.health.WorkloadStats(ctx, c.ID, snap, ns, window)
		if e != nil {
			return nil, e
		}
		sort.SliceStable(stats, func(i, j int) bool { return stats[i].Workload < stats[j].Workload })
		seconds := int64(window / time.Second)
		step := WideStep(max(uint32(max(30, min(seconds/40, 3600))), saturatingTriple(cfg.IntervalSecs)), seconds)
		type sparkKey struct{ ns, workload string }
		mem, rps := map[sparkKey][]any{}, map[sparkKey][]any{}
		span := PlanWSpan(s.o.Now().Unix(), seconds, 0, &step)
		sparks, _ := s.o.Sink.QueryRows(ctx, WideSparkIn(span, c.ID, ns, step))
		for _, row := range sparks {
			k := sparkKey{fleetRowString(row, "namespace"), fleetRowString(row, "workload")}
			mem[k] = append(mem[k], fleetRowNumber(row, "mem"))
			rps[k] = append(rps[k], fleetRowNumber(row, "rps"))
		}
		rows := []any{}
		for _, st := range stats {
			k := sparkKey{st.Namespace, st.Workload}
			m, r := mem[k], rps[k]
			if m == nil {
				m = []any{}
			}
			if r == nil {
				r = []any{}
			}
			v := jsonObject(st)
			v["spark"] = map[string]any{"mem": m, "rps": r}
			rows = append(rows, v)
		}
		var st any
		if status != nil {
			st = jsonObject(status)
		}
		return HealthDigest{"window": label, "step_secs": step, "enabled": cfg.Enabled, "status": st, "namespaces": sortedKeys(namespaces), "workloads": rows}, nil
	})
	if e != nil {
		return nil, e
	}
	return ScopeWorkloads(v, scope), nil
}
func (s *DashboardService) Series(ctx context.Context, user identity.User, id string, q DashboardSeriesQuery) (HealthDigest, error) {
	scope, e := RequireMetrics(ctx, s.o.Store, user, id, q.NS)
	if e != nil {
		return nil, e
	}
	namespaces := selectedNamespaces(scope, q.NS)
	window, e := ParseWindow(queryText(q.Window, "1h"))
	if e != nil {
		return nil, e
	}
	if e = checkIdent("metric", &q.Metric); e != nil {
		return nil, e
	}
	if q.Metric == "" {
		return nil, core.Error{Kind: core.Invalid, Detail: "metric is required"}
	}
	for _, v := range []struct {
		name string
		p    *string
	}{{"workload", q.Workload}, {"pod", q.Pod}} {
		if e = checkIdent(v.name, v.p); e != nil {
			return nil, e
		}
	}
	c, cfg, _, e := s.load(ctx, id)
	if e != nil {
		return nil, e
	}
	if e = s.available(); e != nil {
		return nil, e
	}
	seconds := int64(window / time.Second)
	step := uint32(max(10, min(seconds/120, 3600)))
	if q.Step != nil {
		step = *q.Step
	}
	step = ChartStep(min(uint32(86400), max(uint32(10), max(step, saturatingTriple(cfg.IntervalSecs)))), seconds)
	counter := IsCounter(q.Metric)
	sql := SeriesSQLInNamespaces(c.ID, namespaces, q.Metric, q.Workload, q.Pod, window, step, counter)
	rows, e := s.o.Sink.QueryRows(ctx, sql)
	if e != nil {
		return nil, e
	}
	points := []any{}
	for _, row := range rows {
		m, _ := row.(map[string]any)
		points = append(points, map[string]any{"t": m["t"], "v": fleetRowNumber(row, "v")})
	}
	kind := "gauge"
	if counter {
		kind = "rate"
	}
	return HealthDigest{"metric": q.Metric, "kind": kind, "step_secs": step, "points": points}, nil
}
func (s *DashboardService) Events(ctx context.Context, user identity.User, id string, q DashboardEventsQuery) ([]any, error) {
	reader := k8s.MonitorEventReader{Store: s.o.Store, Sink: s.o.Sink, Prepare: s.o.PrepareEventProjection}
	return reader.Read(ctx, user, id, q)
}
func (s *DashboardService) Health(ctx context.Context, user identity.User, id string, q WindowQuery) (HealthDigest, error) {
	scope, e := RequireMetrics(ctx, s.o.Store, user, id, nil)
	if e != nil {
		return nil, e
	}
	if scope.Kind != NSAll {
		return nil, core.Error{Kind: core.Forbidden, Detail: "the health digest needs metrics on the whole cluster"}
	}
	label := queryText(q.Window, "1h")
	window, e := ParseWindow(label)
	if e != nil {
		return nil, e
	}
	c, cfg, status, e := s.load(ctx, id)
	if e != nil {
		return nil, e
	}
	if status == nil {
		st := k8s.EmptyMonitorStatus(c.ID)
		status = &st
	}
	compact := func(message string) HealthDigest {
		return HealthDigest{"cluster": c.Name, "cluster_id": c.ID, "window": label, "collector": map[string]any{"enabled": cfg.Enabled, "ok": false, "error": message}}
	}
	if s.available() != nil {
		return compact("usage engine (ClickHouse) is not available"), nil
	}
	if !cfg.Enabled {
		return compact("monitoring is disabled for this cluster"), nil
	}
	return s.cachedCycle(ctx, fmt.Sprintf("hd:%s:%s", c.ID, label), cycleKey(status), func() (HealthDigest, error) {
		snap := s.snapshot(ctx, c.ID, status)
		return s.health.Health(ctx, c, *status, snap, cfg.Enabled, window, label)
	})
}

func jsonU64(v any) uint64 {
	switch n := v.(type) {
	case uint64:
		return n
	case uint32:
		return uint64(n)
	case int:
		if n >= 0 {
			return uint64(n)
		}
	case int64:
		if n >= 0 {
			return uint64(n)
		}
	case json.Number:
		text := n.String()
		if text == "" {
			return 0
		}
		for _, b := range []byte(text) {
			if b < '0' || b > '9' {
				return 0
			}
		}
		u, e := strconv.ParseUint(text, 10, 64)
		if e == nil {
			return u
		}
	}
	return 0
}
