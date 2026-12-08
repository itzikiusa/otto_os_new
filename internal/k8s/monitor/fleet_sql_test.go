package monitor

import (
	"strings"
	"testing"
	"time"
)

func fleetFilterFixture(t *testing.T) FleetFilter {
	t.Helper()
	f, e := ParseFleetFilter(ptr("c1,c2"), ptr("shop"), ptr("web"), nil)
	if e != nil {
		t.Fatal(e)
	}
	return f
}
func TestSourceMonitorFleetFilterAndGrantScope(t *testing.T) {
	f := fleetFilterFixture(t)
	if f.SQL() != " AND cluster_id IN ('c1', 'c2') AND namespace = 'shop' AND workload = 'web'" {
		t.Fatal(f.SQL())
	}
	for _, tc := range [][4]*string{{ptr("c1;drop"), nil, nil, nil}, {nil, ptr("a b"), nil, nil}, {nil, nil, nil, ptr("p'1")}} {
		if _, e := ParseFleetFilter(tc[0], tc[1], tc[2], tc[3]); e == nil {
			t.Fatal(tc)
		}
	}
	empty, e := ParseFleetFilter(ptr(" , "), nil, nil, nil)
	if e != nil || empty.SQL() != "" {
		t.Fatal(empty, e)
	}
	ns := []string{"shop"}
	scope := FleetScope{{Cluster: "c1", Namespaces: &ns}, {Cluster: "c2"}}
	f = FleetFilter{Scope: &scope}
	expected := " AND ((cluster_id = 'c1' AND namespace IN ('shop')) OR cluster_id = 'c2')"
	if f.SQL() != expected {
		t.Fatal(f.SQL())
	}
	if !FleetScopeAllows(&scope, "c1", "shop") || FleetScopeAllows(&scope, "c1", "payments") || !FleetScopeAllows(&scope, "c2", "anything") || FleetScopeAllows(&scope, "c3", "shop") || !FleetScopeAllows(nil, "c3", "shop") || FleetScopeSQL(FleetScope{}) != " AND 0" {
		t.Fatal("scope")
	}
	for _, sql := range []string{FleetMemorySQL(f, time.Hour, FleetWorkload), FleetRestartsSQL(f, time.Hour, FleetPod), FleetRatesSQL(f, time.Hour, FleetWorkload), FleetLatencyBucketsSQL(f, time.Hour, FleetPod), FleetLatencyAvgSQL(f, time.Hour, FleetWorkload), FleetRequestsSQL(f, time.Hour), FleetPodsSQL(f, time.Hour, 10), FleetSeriesSQL(f, time.Hour, FleetRestarts, ByCluster, 60), FleetWideSeriesSQL(f, time.Hour, FleetMem, ByNamespace, 60)} {
		if !strings.Contains(sql, "namespace IN ('shop')") {
			t.Fatal(sql)
		}
	}
}
func TestSourceMonitorFleetTableAndSeriesSQL(t *testing.T) {
	f := fleetFilterFixture(t)
	w := time.Hour
	m := FleetMemorySQL(f, w, FleetWorkload)
	for _, part := range []string{"GROUP BY cluster_id, namespace, workload, pod, metric", "multiIf(metric = 'mem_working_set_bytes', 0", "cluster_id IN ('c1', 'c2')"} {
		if !strings.Contains(m, part) {
			t.Fatal(part, m)
		}
	}
	if !strings.Contains(FleetMemorySQL(f, w, FleetPod), "GROUP BY cluster_id, namespace, workload, pod, pod, metric") {
		t.Fatal("source duplicate pod column preserved")
	}
	r := FleetRestartsSQL(f, w, FleetWorkload)
	if !strings.Contains(r, "kind IN ('restart', 'churn')") {
		t.Fatal(r)
	}
	rates := FleetRatesSQL(f, w, FleetWorkload)
	for _, part := range []string{" AS rps", "FROM k8s_samples_1m", "GROUP BY cluster_id, namespace, workload, pod, series", "startsWith("} {
		if !strings.Contains(rates, part) {
			t.Fatal(part, rates)
		}
	}
	if !strings.Contains(FleetLatencyBucketsSQL(f, w, FleetWorkload), "lb['le'] AS le") || !strings.Contains(FleetLatencyAvgSQL(f, w, FleetWorkload), "1000 * sumIf") {
		t.Fatal("latency")
	}
	s := FleetSeriesSQL(f, 24*time.Hour, FleetRestarts, ByCluster, 600)
	if !strings.Contains(s, "class AS g") || !strings.Contains(s, "kind = 'restart'") {
		t.Fatal(s)
	}
	s = FleetSeriesSQL(f, 24*time.Hour, FleetMem, ByWorkload, 600)
	for _, part := range []string{"concat(cluster_id, '/', namespace, '/', workload) AS g", "argMin(v, rank)", "FROM k8s_samples_5m"} {
		if !strings.Contains(s, part) {
			t.Fatal(part, s)
		}
	}
	if !strings.Contains(FleetSeriesSQL(f, 24*time.Hour, FleetRPS, ByNamespace, 5), "/ 10 AS v") || !strings.Contains(FleetSeriesSQL(f, w, FleetErr, ByPod, 60), "100 * sumIf(d, startsWith(") || !strings.Contains(FleetSeriesSQL(f, w, FleetLatency, ByCluster, 60), "is_count") {
		t.Fatal("series")
	}
	if _, e := ParseSeriesMetric("cpu"); e == nil {
		t.Fatal("metric")
	}
	if _, e := ParseSeriesBy(ptr("node")); e == nil {
		t.Fatal("by")
	}
	if _, e := ParseFleetGroup(ptr(" pod ")); e == nil {
		t.Fatal("group is not trimmed")
	}
}
func TestSourceMonitorFleetEventsRequestsInventory(t *testing.T) {
	f := fleetFilterFixture(t)
	page, total, e := FleetEventsSQL(f, time.Hour, ptr("oom"), "class", false, 50, 100)
	if e != nil || !strings.Contains(page, "ORDER BY class ASC, ts DESC LIMIT 50 OFFSET 100") || !strings.Contains(page, "class = 'oom'") || !strings.HasPrefix(total, "SELECT count() AS n") || !strings.Contains(total, "class = 'oom'") {
		t.Fatal(page, total, e)
	}
	if _, _, e = FleetEventsSQL(f, time.Hour, nil, "detail; DROP", true, 1, 0); e == nil {
		t.Fatal("sort injection")
	}
	churn, _, e := FleetEventsSQL(f, time.Hour, ptr("churn"), "", true, 5000, 0)
	if e != nil || !strings.Contains(churn, "kind = 'churn'") || !strings.Contains(churn, "LIMIT 1000") {
		t.Fatal(churn, e)
	}
	q := FleetRequestsSQL(f, time.Hour)
	for _, part := range []string{"labels['path'] != ''", "lb['method'] AS method", "LIMIT 500"} {
		if !strings.Contains(q, part) {
			t.Fatal(part, q)
		}
	}
	q = FleetFiltersSQL(6 * time.Hour)
	if !strings.Contains(q, "UNION ALL") || !strings.Contains(q, "FROM k8s_pods_1h WHERE t >= toDateTime(") || !strings.Contains(q, "INTERVAL 21600 SECOND") {
		t.Fatal(q)
	}
	q = FleetPodsSQL(f, time.Hour, 99999)
	if !strings.Contains(q, "LIMIT 5000") || !strings.Contains(q, "workload = 'web'") {
		t.Fatal(q)
	}
	if SeriesMetricUnit(FleetRestarts) != "count" || SeriesMetricUnit(FleetMem) != "bytes" || SeriesMetricUnit(FleetRPS) != "rate" || SeriesMetricUnit(FleetErr) != "percent" || SeriesMetricUnit(FleetLatency) != "ms" {
		t.Fatal("units")
	}
}

func TestSourceMonitorFleetFilterSomeEmptyIsNotNone(t *testing.T) {
	empty := ""
	f := FleetFilter{Namespace: &empty, Workload: &empty, Pod: &empty}
	if got := f.SQL(); got != " AND namespace = '' AND workload = '' AND pod = ''" {
		t.Fatal(got)
	}
}
