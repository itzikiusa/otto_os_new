package monitor

// Source: monitor/fleet.rs pure filters, scopes and SQL. Scope is exclusively
// server-derived; it is never accepted from a request's query string.
import (
	"embed"
	"fmt"
	"otto/internal/core"
	"strings"
	"time"
)

type FleetScopeEntry struct {
	Cluster    string
	Namespaces *[]string
}
type FleetScope []FleetScopeEntry
type FleetFilter struct {
	Clusters                 []string
	Namespace, Workload, Pod *string
	Scope                    *FleetScope
}

func FleetScopeSQL(scope FleetScope) string {
	if len(scope) == 0 {
		return " AND 0"
	}
	parts := make([]string, 0, len(scope))
	for _, entry := range scope {
		part := "cluster_id = " + SQLStr(entry.Cluster)
		if entry.Namespaces != nil {
			if len(*entry.Namespaces) == 0 {
				part = "0"
			} else {
				part = "(" + part + " AND namespace IN (" + inList(*entry.Namespaces) + "))"
			}
		}
		parts = append(parts, part)
	}
	return " AND (" + strings.Join(parts, " OR ") + ")"
}
func FleetScopeAllows(scope *FleetScope, cluster, namespace string) bool {
	if scope == nil {
		return true
	}
	for _, entry := range *scope {
		if entry.Cluster == cluster && (entry.Namespaces == nil || contains(*entry.Namespaces, namespace)) {
			return true
		}
	}
	return false
}
func fleetScopeHasCluster(scope *FleetScope, cluster string) bool {
	if scope == nil {
		return true
	}
	for _, entry := range *scope {
		if entry.Cluster == cluster {
			return true
		}
	}
	return false
}
func ParseFleetFilter(cluster, ns, workload, pod *string) (FleetFilter, error) {
	f := FleetFilter{Clusters: []string{}}
	raw := ""
	if cluster != nil {
		raw = *cluster
	}
	for _, c := range strings.Split(raw, ",") {
		c = strings.TrimSpace(c)
		if c != "" {
			if !IdentOK(c) {
				return f, core.Error{Kind: core.Invalid, Detail: "bad cluster"}
			}
			f.Clusters = append(f.Clusters, c)
		}
	}
	opt := func(name string, raw *string) (*string, error) {
		if raw == nil {
			return nil, nil
		}
		s := strings.TrimSpace(*raw)
		if s == "" {
			return nil, nil
		}
		if !IdentOK(s) {
			return nil, core.Error{Kind: core.Invalid, Detail: "bad " + name}
		}
		return &s, nil
	}
	var e error
	if f.Namespace, e = opt("ns", ns); e != nil {
		return f, e
	}
	if f.Workload, e = opt("workload", workload); e != nil {
		return f, e
	}
	if f.Pod, e = opt("pod", pod); e != nil {
		return f, e
	}
	return f, nil
}
func (f FleetFilter) SQL() string {
	var q strings.Builder
	if len(f.Clusters) > 0 {
		q.WriteString(cidsFilter(f.Clusters))
	}
	for _, field := range []struct {
		col   string
		value *string
	}{{"namespace", f.Namespace}, {"workload", f.Workload}, {"pod", f.Pod}} {
		if field.value != nil {
			q.WriteString(" AND " + field.col + " = " + SQLStr(*field.value))
		}
	}
	if f.Scope != nil {
		q.WriteString(FleetScopeSQL(*f.Scope))
	}
	return q.String()
}

type FleetGroup uint8

const (
	FleetWorkload FleetGroup = iota
	FleetPod
)

func ParseFleetGroup(raw *string) (FleetGroup, error) {
	s := ""
	if raw != nil {
		s = *raw
	}
	switch s {
	case "", "workload":
		return FleetWorkload, nil
	case "pod":
		return FleetPod, nil
	default:
		return 0, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("bad group '%s' (workload|pod)", s)}
	}
}
func (g FleetGroup) cols() string     { return Level(g).Cols() }
func (g FleetGroup) baseCols() string { return workloadCols }

type SeriesMetric string

const (
	FleetRestarts SeriesMetric = "restarts"
	FleetMem      SeriesMetric = "mem"
	FleetRPS      SeriesMetric = "rps"
	FleetErr      SeriesMetric = "err"
	FleetLatency  SeriesMetric = "latency"
)

func ParseSeriesMetric(s string) (SeriesMetric, error) {
	switch SeriesMetric(s) {
	case FleetRestarts, FleetMem, FleetRPS, FleetErr, FleetLatency:
		return SeriesMetric(s), nil
	default:
		return "", core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("bad metric '%s' (restarts|mem|rps|err|latency)", s)}
	}
}
func SeriesMetricUnit(metric SeriesMetric) string {
	switch metric {
	case FleetRestarts:
		return "count"
	case FleetMem:
		return "bytes"
	case FleetRPS:
		return "rate"
	case FleetErr:
		return "percent"
	case FleetLatency:
		return "ms"
	default:
		panic("invalid fleet metric")
	}
}

type SeriesBy string

const (
	ByCluster   SeriesBy = "cluster"
	ByNamespace SeriesBy = "namespace"
	ByWorkload  SeriesBy = "workload"
	ByPod       SeriesBy = "pod"
)

func ParseSeriesBy(raw *string) (SeriesBy, error) {
	s := ""
	if raw != nil {
		s = *raw
	}
	switch SeriesBy(s) {
	case "", ByCluster:
		return ByCluster, nil
	case ByNamespace, ByWorkload, ByPod:
		return SeriesBy(s), nil
	default:
		return "", core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("bad by '%s' (cluster|namespace|workload|pod)", s)}
	}
}
func (by SeriesBy) expr() string {
	switch by {
	case ByCluster:
		return "cluster_id"
	case ByNamespace:
		return "concat(cluster_id, '/', namespace)"
	case ByWorkload:
		return "concat(cluster_id, '/', namespace, '/', workload)"
	case ByPod:
		return "concat(cluster_id, '/', namespace, '/', pod)"
	default:
		panic("invalid fleet grouping")
	}
}

//go:embed fleet_sql/*.sql
var fleetTemplates embed.FS

func fleetTemplate(name string, args ...string) string {
	b, e := fleetTemplates.ReadFile("fleet_sql/" + name + ".sql")
	if e != nil {
		panic(e)
	}
	replacements := []string{}
	for i := 0; i < len(args); i += 2 {
		replacements = append(replacements, "{"+args[i]+"}", args[i+1])
	}
	return strings.NewReplacer(replacements...).Replace(string(b))
}
func FleetSpanFor(window time.Duration, step *uint32) Span {
	return PlanSpan(nowSecs(), int64(window/time.Second), 0, step)
}
func inventoryFrom(window time.Duration) int64 {
	return divEuclid(nowSecs()-max(int64(window/time.Second), 1), 3600) * 3600
}
func eventsRange(window time.Duration) string {
	return fmt.Sprintf("ts >= now() - INTERVAL %d SECOND", int64(window/time.Second))
}
func memRankExpr() string {
	parts := []string{}
	for i, g := range MemoryGauges {
		parts = append(parts, fmt.Sprintf("metric = %s, %d", SQLStr(g), i))
	}
	return fmt.Sprintf("multiIf(%s, %d)", strings.Join(parts, ", "), len(MemoryGauges))
}
func FleetFiltersSQL(window time.Duration) string {
	return fleetTemplate("filters_sql", "pods", PodsTable, "from", fmt.Sprint(inventoryFrom(window)), "r", eventsRange(window))
}
func FleetPodsSQL(f FleetFilter, window time.Duration, limit uint32) string {
	return fleetTemplate("pods_sql", "pods", PodsTable, "from", fmt.Sprint(inventoryFrom(window)), "f", f.SQL(), "limit", fmt.Sprint(min(5000, max(1, limit))))
}
func FleetMemorySQL(f FleetFilter, window time.Duration, g FleetGroup) string {
	return FleetMemoryIn(FleetSpanFor(window, nil), f, g)
}
func FleetMemoryIn(span Span, f FleetFilter, g FleetGroup) string {
	filter := " AND metric IN (" + inList(MemoryGauges) + ")" + f.SQL()
	return fleetTemplate("memory_in", "cols", g.cols(), "rank", memRankExpr(), "src", span.Source(filter))
}
func FleetRestartsSQL(f FleetFilter, window time.Duration, g FleetGroup) string {
	return fleetTemplate("restarts_sql", "cols", g.cols(), "r", eventsRange(window), "f", f.SQL())
}
func FleetRatesSQL(f FleetFilter, window time.Duration, g FleetGroup) string {
	return FleetRatesIn(FleetSpanFor(window, nil), f, g)
}
func FleetRatesIn(span Span, f FleetFilter, g FleetGroup) string {
	filter := " AND metric IN (" + inList(RequestCounters) + ")" + f.SQL()
	return fleetTemplate("rates_in", "cols", g.cols(), "secs", fmt.Sprint(span.Secs), "code", CodeOfSQL("lb"), "inner", SeriesDeltas(span, g.baseCols(), false, filter))
}
func FleetLatencyBucketsSQL(f FleetFilter, window time.Duration, g FleetGroup) string {
	return FleetLatencyBucketsIn(FleetSpanFor(window, nil), f, g)
}
func FleetLatencyBucketsIn(span Span, f FleetFilter, g FleetGroup) string {
	filter := " AND metric IN (" + inList(LatencyBuckets) + ")" + f.SQL()
	return fleetTemplate("latency_buckets_in", "cols", g.cols(), "inner", SeriesDeltas(span, g.baseCols(), false, filter))
}
func FleetLatencyAvgSQL(f FleetFilter, window time.Duration, g FleetGroup) string {
	return FleetLatencyAvgIn(FleetSpanFor(window, nil), f, g)
}
func FleetLatencyAvgIn(span Span, f FleetFilter, g FleetGroup) string {
	filter := " AND metric IN (" + inList(LatencySums) + ", " + inList(LatencyCounts) + ")" + f.SQL()
	return fleetTemplate("latency_avg_in", "cols", g.cols(), "counts", inList(LatencyCounts), "inner", SeriesDeltas(span, g.baseCols(), true, filter))
}
func FleetSeriesSQL(f FleetFilter, window time.Duration, metric SeriesMetric, by SeriesBy, step uint32) string {
	step = max(step, 10)
	return FleetSeriesIn(FleetSpanFor(window, &step), window, f, metric, by, step)
}
func FleetSeriesIn(span Span, window time.Duration, f FleetFilter, metric SeriesMetric, by SeriesBy, step uint32) string {
	step = max(step, 10)
	var name, filter string
	switch metric {
	case FleetRestarts:
		name = "series_in_0"
	case FleetMem:
		name = "series_in_1"
		filter = " AND metric IN (" + inList(MemoryGauges) + ")"
	case FleetRPS:
		name = "series_in_2"
		filter = " AND metric IN (" + inList(RequestCounters) + ")"
	case FleetErr:
		name = "series_in_3"
		filter = " AND metric IN (" + inList(RequestCounters) + ")"
	case FleetLatency:
		name = "series_in_4"
		filter = " AND metric IN (" + inList(LatencySums) + ", " + inList(LatencyCounts) + ")"
	default:
		panic("invalid fleet metric")
	}
	return fleetTemplate(name, "b_utc", BUTC, "eb", Bucket("ts", step), "r", eventsRange(window), "fs", f.SQL(), "g", by.expr(), "b", Bucket("t", step), "rank", memRankExpr(), "MEAN_V", meanSQL, "DELTA_V", deltaSQL, "step", fmt.Sprint(step), "code", CodeOfSQL("lb"), "counts", inList(LatencyCounts), "src", span.Source(filter+f.SQL()))
}
func FleetWideSeriesSQL(f FleetFilter, window time.Duration, metric SeriesMetric, by SeriesBy, step uint32) string {
	step = max(step, 60)
	if metric == FleetRestarts {
		return FleetSeriesSQL(f, window, metric, by, step)
	}
	wm := WideMem
	switch metric {
	case FleetMem:
		wm = WideMem
	case FleetRPS:
		wm = WideRPS
	case FleetErr:
		wm = WideErr
	case FleetLatency:
		wm = WideLatency
	default:
		panic("invalid fleet metric")
	}
	src := WorkloadLevel
	if by == ByPod || f.Pod != nil {
		src = PodLevel
	}
	return WideSeriesIn(PlanWSpan(nowSecs(), int64(window/time.Second), 0, &step), src, by.expr(), f.SQL(), wm, step)
}
func eventSortColumn(key string) (string, bool) {
	switch key {
	case "ts", "":
		return "ts", true
	case "cluster":
		return "cluster_id", true
	case "namespace", "workload", "pod", "kind", "class", "reason":
		return key, true
	default:
		return "", false
	}
}
func FleetEventsSQL(f FleetFilter, window time.Duration, class *string, sort string, desc bool, limit, offset uint32) (string, string, error) {
	col, ok := eventSortColumn(sort)
	if !ok {
		return "", "", core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("bad sort '%s'", sort)}
	}
	kind := " AND kind IN ('restart', 'churn', 'version')"
	if class != nil && *class != "" {
		switch *class {
		case "k8s_event", "version", "churn":
			kind = " AND kind = " + SQLStr(*class)
		default:
			kind = " AND kind IN ('restart', 'churn') AND class = " + SQLStr(*class)
		}
	}
	where := eventsRange(window) + kind + f.SQL()
	dir := "ASC"
	if desc {
		dir = "DESC"
	}
	page := fleetTemplate("events_sql_0", "ts_utc", TSUTC, "where_", where, "col", col, "dir", dir, "limit", fmt.Sprint(min(1000, max(1, limit))), "offset", fmt.Sprint(offset))
	total := fleetTemplate("events_sql_1", "where_", where)
	return page, total, nil
}
func FleetRequestsSQL(f FleetFilter, window time.Duration) string {
	return FleetRequestsIn(FleetSpanFor(window, nil), f)
}
func FleetRequestsIn(span Span, f FleetFilter) string {
	filter := " AND labels['path'] != '' AND metric IN (" + inList(RequestCounters) + ", " + inList(LatencySums) + ", " + inList(LatencyCounts) + ")" + f.SQL()
	return fleetTemplate("requests_in", "secs", fmt.Sprint(span.Secs), "counters", inList(RequestCounters), "sums", inList(LatencySums), "counts", inList(LatencyCounts), "code", CodeOfSQL("lb"), "inner", SeriesDeltas(span, workloadCols, true, filter))
}
