package monitor

// Source: monitor/schema.rs. The embedded SQL templates are copied verbatim
// from its Rust format literals; only the same named arguments are expanded.
import (
	"embed"
	"fmt"
	"otto/internal/k8s"
	"strings"
)

//go:embed schema_sql/*.sql
var schemaTemplates embed.FS

func schemaTemplate(name string, args ...string) string {
	b, e := schemaTemplates.ReadFile("schema_sql/" + name + ".sql")
	if e != nil {
		panic(e)
	}
	replacements := make([]string, 0, len(args))
	for i := 0; i < len(args); i += 2 {
		replacements = append(replacements, "{"+args[i]+"}", args[i+1])
	}
	return strings.NewReplacer(replacements...).Replace(string(b))
}

const RawKeepDays uint32 = 2
const LatestKeepDays uint32 = 1
const LatestTable = k8s.MonitorLatest
const latestView = "k8s_latest_mv"
const PodsTable = k8s.MonitorPods1H
const podsView = "k8s_pods_1h_mv"
const PodCycleTable = "k8s_pod_cycle"

type Rollup struct {
	Table, View string
	Grain       int64
	KeepDays    uint32
	partition   string
}

var Rollup1M = Rollup{k8s.MonitorSamples1M, "k8s_samples_1m_mv", 60, 2, "toDate(t)"}
var Rollup5M = Rollup{k8s.MonitorSamples5M, "k8s_samples_5m_mv", 300, 14, "toMonday(t)"}
var Rollup1H = Rollup{k8s.MonitorSamples1H, "k8s_samples_1h_mv", 3600, 90, "toYYYYMM(t)"}
var Rollups = []Rollup{Rollup1M, Rollup5M, Rollup1H}

type WideTier struct {
	Grain                              int64
	KeepDays                           uint32
	WLTable, PodTable                  string
	wlView, podView, partition, prefix string
}

var Wide1M = WideTier{60, 2, k8s.MonitorWorkloads1M, k8s.MonitorWidePods1M, "k8s_wl_1m_mv", "k8s_pod_1m_mv", "toDate(t)", "toStartOfHour(t)"}
var Wide5M = WideTier{300, 14, k8s.MonitorWorkloads5M, k8s.MonitorWidePods5M, "k8s_wl_5m_mv", "k8s_pod_5m_mv", "toMonday(t)", "toStartOfDay(t)"}
var Wide1H = WideTier{3600, 90, k8s.MonitorWorkloads1H, k8s.MonitorWidePods1H, "k8s_wl_1h_mv", "k8s_pod_1h_mv", "toYYYYMM(t)", "toMonday(t)"}
var WideTiers = []WideTier{Wide1M, Wide5M, Wide1H}

func KeepDays(defaultDays, retention uint32) uint32 {
	return max(1, min(defaultDays, min(90, max(1, retention))))
}
func BucketExpr(col string, grain int64) string {
	return fmt.Sprintf("toDateTime(intDiv(toUInt32(toUnixTimestamp(%s)), %d) * %d)", col, grain, grain)
}
func Views() []string {
	v := []string{}
	for _, r := range Rollups {
		v = append(v, r.View)
	}
	return append(v, latestView, podsView)
}
func WideTables() []string {
	v := []string{}
	for _, w := range WideTiers {
		v = append(v, w.WLTable, w.PodTable)
	}
	return v
}
func WideTIndexPresentSQL() string {
	return "SELECT table AS name FROM system.data_skipping_indices\n         WHERE database = currentDatabase() AND name = 't_minmax' AND table IN (" + inList(WideTables()) + ")"
}
func WideTIndexAddSQL(table string) string {
	return fmt.Sprintf("ALTER TABLE %s ADD INDEX IF NOT EXISTS t_minmax t TYPE minmax GRANULARITY 1;\nALTER TABLE %s MATERIALIZE INDEX t_minmax", table, table)
}
func SchemaSQL(retention uint32) string {
	ttl := min(90, max(1, retention))
	n := func(v uint32) string { return fmt.Sprint(v) }
	s := schemaTemplate("raw_events", "raw", n(KeepDays(RawKeepDays, ttl)), "ttl", n(ttl))
	for _, r := range Rollups {
		drop := ""
		if r.Grain <= 60 {
			drop = "\nSETTINGS ttl_only_drop_parts = 1"
		}
		s += schemaTemplate("rollup_table", "table", r.Table, "part", r.partition, "keep", n(KeepDays(r.KeepDays, ttl)), "drop_parts", drop)
	}
	return s + schemaTemplate("latest_pods", "LATEST_TABLE", LatestTable, "PODS_TABLE", PodsTable, "latest", n(LatestKeepDays), "ttl", n(ttl))
}
func WideSchemaSQL(retention uint32) string {
	s := schemaTemplate("pod_cycle", "POD_CYCLE_TABLE", PodCycleTable)
	agg := schemaTemplate("wide_aggregates")
	for _, w := range WideTiers {
		drop := ""
		if w.Grain <= 60 {
			drop = ", ttl_only_drop_parts = 1"
		}
		settings := "SETTINGS index_granularity = 1024" + drop
		s += schemaTemplate("wide_tables", "wl", w.WLTable, "pod", w.PodTable, "AGG", agg, "T_INDEX", "INDEX t_minmax t TYPE minmax GRANULARITY 1", "part", w.partition, "prefix", w.prefix, "keep", fmt.Sprint(KeepDays(w.KeepDays, retention)), "settings", settings)
	}
	return s
}
func wideWLSelect(w WideTier) string {
	return schemaTemplate("wide_wl_select", "t", BucketExpr("ts", w.Grain), "POD_CYCLE_TABLE", PodCycleTable)
}
func widePodSelect(w WideTier) string {
	return schemaTemplate("wide_pod_select", "t", BucketExpr("ts", w.Grain), "POD_CYCLE_TABLE", PodCycleTable)
}
func WideViewsSQL() string {
	out := []string{}
	for _, w := range WideTiers {
		out = append(out, fmt.Sprintf("CREATE MATERIALIZED VIEW IF NOT EXISTS %s TO %s AS\n%s", w.wlView, w.WLTable, wideWLSelect(w)), fmt.Sprintf("CREATE MATERIALIZED VIEW IF NOT EXISTS %s TO %s AS\n%s", w.podView, w.PodTable, widePodSelect(w)))
	}
	return strings.Join(out, ";\n\n")
}
func rollupSelect(r Rollup, filter string) string {
	return schemaTemplate("rollup_select", "t", BucketExpr("ts", r.Grain), "filter", filter)
}
func latestSelect(filter string) string { return schemaTemplate("latest_select", "filter", filter) }
func podsSelect(filter string) string {
	return schemaTemplate("pods_select", "t", BucketExpr("ts", 3600), "filter", filter)
}
func ViewsSQL() string {
	out := []string{}
	for _, r := range Rollups {
		out = append(out, fmt.Sprintf("CREATE MATERIALIZED VIEW IF NOT EXISTS %s TO %s AS\n%s", r.View, r.Table, rollupSelect(r, "")))
	}
	out = append(out, fmt.Sprintf("CREATE MATERIALIZED VIEW IF NOT EXISTS %s TO %s AS\n%s", latestView, LatestTable, latestSelect("")), fmt.Sprintf("CREATE MATERIALIZED VIEW IF NOT EXISTS %s TO %s AS\n%s", podsView, PodsTable, podsSelect("")))
	return strings.Join(out, ";\n\n")
}
func ViewsPresentSQL() string {
	return "SELECT count() AS n FROM system.tables WHERE database = currentDatabase() AND name IN (" + inList(Views()) + ")"
}
func BackfillPartitionsSQL() string {
	return "SELECT cluster_id, toString(sample_date) AS d FROM k8s_samples GROUP BY cluster_id, sample_date ORDER BY d, cluster_id"
}
func ExpiredRawPartitionsSQL(retention uint32) string {
	return fmt.Sprintf("SELECT DISTINCT _partition_id AS pid FROM k8s_samples WHERE sample_date < today() - %d", KeepDays(RawKeepDays, retention))
}
func DropRawPartitionSQL(id string) string {
	return "ALTER TABLE k8s_samples DROP PARTITION ID " + SQLStr(id)
}
func AlterTTLSQL(retention uint32) string {
	ttl := min(90, max(1, retention))
	const noRewrite = " SETTINGS materialize_ttl_after_modify = 0"
	mk := func(table, date string, keep uint32) string {
		return fmt.Sprintf("ALTER TABLE %s MODIFY TTL %s + INTERVAL %d DAY%s", table, date, keep, noRewrite)
	}
	v := []string{mk("k8s_samples", "sample_date", KeepDays(RawKeepDays, ttl)), mk("k8s_events", "event_date", ttl)}
	for _, r := range Rollups {
		v = append(v, mk(r.Table, "t", KeepDays(r.KeepDays, ttl)))
	}
	v = append(v, mk(PodsTable, "t", ttl))
	for _, w := range WideTiers {
		for _, table := range []string{w.WLTable, w.PodTable} {
			v = append(v, mk(table, "t", KeepDays(w.KeepDays, ttl)))
		}
	}
	return strings.Join(v, ";\n")
}
func PurgeClusterSQL(cluster string, before *string) []string {
	return k8s.MonitorPurgeSQL(cluster, before)
}
