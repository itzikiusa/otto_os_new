package monitor

import (
	"strings"
	"testing"
	"time"
)

func TestSourceMonitorSeriesSQLCounterAndGauge(t *testing.T) {
	wl := "auditlog"
	q := SeriesSQL("c1", "http_requests_total", &wl, nil, time.Hour, 60, true)
	for _, s := range []string{"namespace", "FROM k8s_samples_1m WHERE t >=", "greatest(0, max(v_max) - min(v_min)) / 60", "AND workload = 'auditlog'", "GROUP BY b, pod, series", "formatDateTime(b, '%Y-%m-%dT%H:%i:%SZ', 'UTC')"} {
		if !strings.Contains(q, s) {
			t.Fatal(s, q)
		}
	}
	gauge := SeriesSQL("c1", "heap", nil, nil, time.Hour, 60, false)
	if !strings.Contains(gauge, "sum(v_sum) / sum(n)") || strings.Contains(gauge, "greatest(0") {
		t.Fatal(gauge)
	}
	if !strings.Contains(SeriesSQL("c1", "m", nil, nil, time.Hour, 30, false), "FROM k8s_samples WHERE ts >=") {
		t.Fatal("subminute raw")
	}
	ns := []string{"one", "two"}
	restricted := SeriesSQLInNamespaces("c1", &ns, "m", nil, nil, time.Hour, 60, false)
	if !strings.Contains(restricted, "AND namespace IN ('one', 'two')") {
		t.Fatal(restricted)
	}
	empty := []string{}
	if !strings.Contains(SeriesSQLInNamespaces("c1", &empty, "m", nil, nil, time.Hour, 60, false), " AND 0") {
		t.Fatal("empty namespace scope")
	}
	if NSInFilter(nil) != "" || NSInFilter(&empty) != " AND 0" {
		t.Fatal("scope nil vs empty")
	}
}
func TestSourceMonitorSampleBuildersEscapingAndRanges(t *testing.T) {
	ns := "shop"
	span := PlanSpan(1790001234, 25*3600, 3600, nil)
	ids := []string{"c'1"}
	for _, q := range []string{MemoryBetweenIn(span, ids, &ns), RequestRatesIn(span, ids, &ns), LatencyBucketsIn(span, ids, &ns), LatencyAvgIn(span, ids, &ns)} {
		for _, s := range []string{"cluster_id IN ('c\\'1')", "AND namespace = 'shop'", "FROM k8s_samples_1h WHERE t >=", " AND t < toDateTime("} {
			if !strings.Contains(q, s) {
				t.Fatal(s, q)
			}
		}
		if strings.Contains(q, "now() - INTERVAL") {
			t.Fatal("planned source", q)
		}
	}
	q := RequestRatesIn(span, ids, &ns)
	if !strings.Contains(q, "sum(delta) / 86400 AS rps") || !strings.Contains(q, "startsWith(if(lb['code']") || !strings.Contains(q, "any(labels) AS lb") {
		t.Fatal(q)
	}
	latest := LatestMemorySQL(ids, nil, 900)
	if !strings.Contains(latest, "FROM k8s_latest") || !strings.Contains(latest, "argMax(last_value, last_ts)") || !strings.Contains(latest, "last_ts >= now() - INTERVAL 900 SECOND") {
		t.Fatal(latest)
	}
	counts := RestartCountsSQL(ids, &ns, time.Hour)
	if !strings.Contains(counts, "kind IN ('restart', 'churn')") || !strings.Contains(counts, "ts >= now() - INTERVAL 3600 SECOND") {
		t.Fatal(counts)
	}
	spark := WorkloadSparkIn(span, "c1", &ns, RequestCounters, 60, true)
	if !strings.Contains(spark, "GROUP BY workload, b, pod, series") || !strings.Contains(spark, "AND namespace = 'shop'") {
		t.Fatal(spark)
	}
}
func TestSourceMonitorWideSQLBuilders(t *testing.T) {
	s := PlanWSpan(1790001234, 86400, 0, nil)
	q := WideTotalsIn(s, WorkloadLevel, WorkloadLevel, " AND cluster_id = 'c1'")
	for _, part := range []string{"FROM k8s_wl_1h WHERE t >=", "max(pods_max) AS pods", "sum(req) AS req", "tupleElement(max(mem_last), 2) AS last_mem", "GROUP BY cluster_id, namespace, workload"} {
		if !strings.Contains(q, part) {
			t.Fatal(part, q)
		}
	}
	pod := WideTotalsIn(s, PodLevel, PodLevel, "")
	if !strings.Contains(pod, "FROM k8s_pod_1h") || !strings.Contains(pod, "uniqExact(pod) AS pods") || !strings.Contains(pod, "GROUP BY cluster_id, namespace, workload, pod") {
		t.Fatal(pod)
	}
	spark := WideSparkIn(s, "c1", nil, 3600)
	if !strings.Contains(spark, "GROUP BY namespace, workload, b ORDER BY namespace, workload, b") || !strings.Contains(spark, "sum(mem_sum) / sum(n)") {
		t.Fatal(spark)
	}
	for _, tc := range []struct {
		metric WideMetric
		part   string
	}{{WideMem, "sum(mem_sum) / sum(n)"}, {WideRPS, "sum(req) / 3600"}, {WideErr, "100 * sum(err) / sum(req)"}, {WideLatency, "1000 * sum(lat_sum) / sum(lat_cnt)"}} {
		q := WideSeriesIn(s, WorkloadLevel, "workload", "", tc.metric, 3600)
		if !strings.Contains(q, tc.part) || !strings.Contains(q, "FROM k8s_wl_1h WHERE t >=") {
			t.Fatal(q)
		}
	}
	if !strings.Contains(WideSeriesIn(s, PodLevel, "pod", "", WideMem, 60), "sum(mem_sum) / sum(mem_n)") {
		t.Fatal("pod memory denominator")
	}
}
func TestSourceMonitorEventsSQLFiltersAndLimits(t *testing.T) {
	wl := "api"
	ns := []string{"shop"}
	for _, tc := range []struct {
		class *string
		part  string
	}{{nil, "kind IN ('restart', 'churn', 'version')"}, {queryStringPtr("k8s_event"), "kind = 'k8s_event'"}, {queryStringPtr("version"), "kind = 'version'"}, {queryStringPtr("oom"), "kind IN ('restart', 'churn') AND class = 'oom'"}} {
		q := EventsSQLInNamespaces("c1", &ns, time.Hour, tc.class, &wl, 2000)
		for _, part := range []string{tc.part, "LIMIT 1000", "AND workload = 'api'", "AND namespace IN ('shop')", "formatDateTime(ts, '%Y-%m-%dT%H:%i:%SZ', 'UTC')"} {
			if !strings.Contains(q, part) {
				t.Fatal(part, q)
			}
		}
	}
	if !strings.HasSuffix(RecentRestartsSQL("c1", time.Hour, 0), "LIMIT 1") {
		t.Fatal("limit floor")
	}
	// Every identifier is validated by HTTP first; literal builders still escape data.
	q := EventsSQL("c'1", time.Hour, queryStringPtr("a'b"), nil, 1)
	if !strings.Contains(q, "cluster_id = 'c\\'1'") || !strings.Contains(q, "class = 'a\\'b'") {
		t.Fatal(q)
	}
}

func queryStringPtr(s string) *string { return &s }
