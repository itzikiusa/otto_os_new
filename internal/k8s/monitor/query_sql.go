package monitor

// Source: monitor/queries.rs. Callers validate identifier-like inputs with
// IdentOK before these builders; all string literal values are still escaped.
import (
	"embed"
	"fmt"
	"otto/internal/k8s"
	"strings"
	"time"
)

//go:embed query_sql/*.sql
var queryTemplates embed.FS

func queryTemplate(name string, args ...string) string {
	b, e := queryTemplates.ReadFile("query_sql/" + name + ".sql")
	if e != nil {
		panic(e)
	}
	replacements := []string{}
	for i := 0; i < len(args); i += 2 {
		replacements = append(replacements, "{"+args[i]+"}", args[i+1])
	}
	return strings.NewReplacer(replacements...).Replace(string(b))
}

const deltaSQL = "greatest(0, max(v_max) - min(v_min))"
const meanSQL = "sum(v_sum) / sum(n)"
const TSUTC = k8s.MonitorTimestampUTC
const BUTC = "formatDateTime(b, '%Y-%m-%dT%H:%i:%SZ', 'UTC')"

func nowSecs() int64 { return time.Now().Unix() }
func CodeOfSQL(col string) string {
	return fmt.Sprintf("if(%s['code'] != '', %s['code'], if(%s['status'] != '', %s['status'], %s['status_code']))", col, col, col, col, col)
}

func optionalFilter(col string, v *string) string { return k8s.MonitorSQLOptionalFilter(col, v) }
func NSInFilter(namespaces *[]string) string      { return k8s.MonitorSQLNamespaces(namespaces) }
func cidsFilter(ids []string) string              { return " AND cluster_id IN (" + inList(ids) + ")" }
func tsRange(back, until int64) string            { return k8s.MonitorSQLTimeRange(back, until) }
func LatestMemorySQL(ids []string, ns *string, lookback int64) string {
	return queryTemplate("latest_memory_sql", "latest", LatestTable, "cids", inList(ids), "gauges", inList(MemoryGauges), "lookback_secs", fmt.Sprint(lookback), "ns", optionalFilter("namespace", ns))
}
func MemoryBetweenSQL(ids []string, ns *string, back, until int64) string {
	return MemoryBetweenIn(PlanSpan(nowSecs(), back, until, nil), ids, ns)
}
func metricFilter(ids, metrics []string, ns *string) string {
	return cidsFilter(ids) + " AND metric IN (" + inList(metrics) + ")" + optionalFilter("namespace", ns)
}
func MemoryBetweenIn(span Span, ids []string, ns *string) string {
	return queryTemplate("memory_between_in", "src", span.Source(metricFilter(ids, MemoryGauges, ns)))
}
func RestartCountsSQL(ids []string, ns *string, window time.Duration) string {
	return queryTemplate("restart_counts_sql", "cids", inList(ids), "range", tsRange(int64(window/time.Second), 0), "ns", optionalFilter("namespace", ns))
}
func SeriesDeltas(span Span, cols string, byMetric bool, filter string) string {
	m := ""
	if byMetric {
		m = ", metric"
	}
	return queryTemplate("series_deltas", "cols", cols, "m", m, "DELTA", deltaSQL, "src", span.Source(filter))
}

const workloadCols = "cluster_id, namespace, workload"

func RequestRatesSQL(ids []string, ns *string, back, until int64) string {
	return RequestRatesIn(PlanSpan(nowSecs(), back, until, nil), ids, ns)
}
func RequestRatesIn(span Span, ids []string, ns *string) string {
	return queryTemplate("request_rates_in", "cols", workloadCols, "secs", fmt.Sprint(span.Secs), "code", CodeOfSQL("lb"), "inner", SeriesDeltas(span, workloadCols, false, metricFilter(ids, RequestCounters, ns)))
}
func LatencyBucketsSQL(ids []string, ns *string, back, until int64) string {
	return LatencyBucketsIn(PlanSpan(nowSecs(), back, until, nil), ids, ns)
}
func LatencyBucketsIn(span Span, ids []string, ns *string) string {
	return queryTemplate("latency_buckets_in", "cols", workloadCols, "inner", SeriesDeltas(span, workloadCols, false, metricFilter(ids, LatencyBuckets, ns)))
}
func LatencyAvgSQL(ids []string, ns *string, back, until int64) string {
	return LatencyAvgIn(PlanSpan(nowSecs(), back, until, nil), ids, ns)
}
func LatencyAvgIn(span Span, ids []string, ns *string) string {
	filter := cidsFilter(ids) + " AND metric IN (" + inList(LatencySums) + ", " + inList(LatencyCounts) + ")" + optionalFilter("namespace", ns)
	return queryTemplate("latency_avg_in", "cols", workloadCols, "counts", inList(LatencyCounts), "inner", SeriesDeltas(span, workloadCols, true, filter))
}
func bucketValue(counter bool, step uint32) string {
	if counter {
		return fmt.Sprintf("%s / %d", deltaSQL, step)
	}
	return meanSQL
}
func SeriesSQL(cluster, metric string, workload, pod *string, window time.Duration, step uint32, counter bool) string {
	return SeriesSQLInNamespaces(cluster, nil, metric, workload, pod, window, step, counter)
}
func SeriesSQLInNamespaces(cluster string, namespaces *[]string, metric string, workload, pod *string, window time.Duration, step uint32, counter bool) string {
	step = max(step, 10)
	return seriesInFiltered(PlanSpan(nowSecs(), int64(window/time.Second), 0, &step), cluster, metric, workload, pod, step, counter, NSInFilter(namespaces))
}
func SeriesIn(span Span, cluster, metric string, workload, pod *string, step uint32, counter bool) string {
	return seriesInFiltered(span, cluster, metric, workload, pod, step, counter, "")
}
func seriesInFiltered(span Span, cluster, metric string, workload, pod *string, step uint32, counter bool, extra string) string {
	step = max(step, 10)
	filter := " AND cluster_id = " + SQLStr(cluster) + " AND metric = " + SQLStr(metric) + optionalFilter("workload", workload) + optionalFilter("pod", pod) + extra
	return queryTemplate("series_in_filtered", "b_utc", BUTC, "b", Bucket("t", step), "agg", bucketValue(counter, step), "src", span.Source(filter))
}
func WorkloadSparkSQL(cluster string, ns *string, metrics []string, window time.Duration, step uint32, counter bool) string {
	step = max(step, 10)
	return WorkloadSparkIn(PlanSpan(nowSecs(), int64(window/time.Second), 0, &step), cluster, ns, metrics, step, counter)
}
func WorkloadSparkIn(span Span, cluster string, ns *string, metrics []string, step uint32, counter bool) string {
	step = max(step, 10)
	filter := " AND cluster_id = " + SQLStr(cluster) + " AND metric IN (" + inList(metrics) + ")" + optionalFilter("namespace", ns)
	return queryTemplate("workload_spark_in", "b_utc", BUTC, "b", Bucket("t", step), "agg", bucketValue(counter, step), "src", span.Source(filter))
}
func WideTotalsIn(span WSpan, src, group Level, filter string) string {
	pods := "max(pods_max)"
	if src == PodLevel {
		pods = "uniqExact(pod)"
	}
	return queryTemplate("wide_totals_in", "cols", group.Cols(), "pods", pods, "table", span.Table(src), "time", span.timeFilter(), "filter", filter)
}
func WideSparkIn(span WSpan, cluster string, ns *string, step uint32) string {
	step = max(step, 60)
	return queryTemplate("wide_spark_in", "b_utc", BUTC, "step", fmt.Sprint(step), "b", Bucket("t", step), "table", span.Table(WorkloadLevel), "time", span.timeFilter(), "cid", SQLStr(cluster), "ns", optionalFilter("namespace", ns))
}

type WideMetric uint8

const (
	WideMem WideMetric = iota
	WideRPS
	WideErr
	WideLatency
)

func WideSeriesIn(span WSpan, src Level, gExpr, filter string, metric WideMetric, step uint32) string {
	step = max(step, 60)
	name := "wide_series_in_1"
	v := "if(sum(lat_cnt) > 0, 1000 * sum(lat_sum) / sum(lat_cnt), 0)"
	switch metric {
	case WideMem:
		name = "wide_series_in_0"
		v = "if(sum(n) > 0, sum(mem_sum) / sum(n), 0)"
		if src == PodLevel {
			v = "if(sum(mem_n) > 0, sum(mem_sum) / sum(mem_n), 0)"
		}
	case WideRPS:
		v = fmt.Sprintf("sum(req) / %d", step)
	case WideErr:
		v = "if(sum(req) > 0, 100 * sum(err) / sum(req), 0)"
	}
	return queryTemplate(name, "b_utc", BUTC, "g_expr", gExpr, "b", Bucket("t", step), "cols", src.Cols(), "v", v, "table", span.Table(src), "time", span.timeFilter(), "filter", filter)
}
func EventsSQL(cluster string, window time.Duration, class, workload *string, limit uint32) string {
	return EventsSQLInNamespaces(cluster, nil, window, class, workload, limit)
}
func EventsSQLInNamespaces(cluster string, namespaces *[]string, window time.Duration, class, workload *string, limit uint32) string {
	return k8s.MonitorEventsSQL(cluster, namespaces, window, class, workload, limit)
}
func RecentRestartsSQL(cluster string, window time.Duration, limit uint32) string {
	return EventsSQL(cluster, window, nil, nil, limit)
}
