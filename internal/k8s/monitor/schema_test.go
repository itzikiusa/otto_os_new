package monitor

import (
	"strings"
	"testing"
)

func TestSourceMonitorDDLHasEveryTierAndTTLs(t *testing.T) {
	s := SchemaSQL(14)
	for _, table := range []string{"k8s_samples", "k8s_events", "k8s_samples_1m", "k8s_samples_5m", "k8s_samples_1h", "k8s_latest", "k8s_pods_1h"} {
		if !strings.Contains(s, "CREATE TABLE IF NOT EXISTS "+table+" (") {
			t.Fatal(table)
		}
	}
	for _, part := range []string{"labels        Map(LowCardinality(String), String)", "TTL sample_date + INTERVAL 2 DAY", "TTL event_date + INTERVAL 14 DAY", "ENGINE = AggregatingMergeTree", "ENGINE = ReplacingMergeTree(last_ts)", "ORDER BY (cluster_id, metric, toStartOfHour(t),"} {
		if !strings.Contains(s, part) {
			t.Fatal(part)
		}
	}
	if strings.Count(s, "TTL t + INTERVAL 14 DAY") != 3 || strings.Count(s, "TTL t + INTERVAL 2 DAY") != 1 {
		t.Fatal(s)
	}
	if strings.Contains(s, "'") || !strings.Contains(SchemaSQL(90), "TTL t + INTERVAL 90 DAY") {
		t.Fatal("DDL literal or90day missing")
	}
	if !strings.Contains(SchemaSQL(0), "TTL sample_date + INTERVAL 1 DAY") || !strings.Contains(SchemaSQL(999), "TTL event_date + INTERVAL 90 DAY") {
		t.Fatal("clamps")
	}
}
func TestSourceMonitorWideTierDDLViewsAndTimeIndexes(t *testing.T) {
	s := WideSchemaSQL(30)
	if !strings.Contains(s, "CREATE TABLE IF NOT EXISTS k8s_pod_cycle (") || !strings.Contains(s, ") ENGINE = Null") {
		t.Fatal(s)
	}
	for _, table := range WideTables() {
		if !strings.Contains(s, "CREATE TABLE IF NOT EXISTS "+table+" (") {
			t.Fatal(table)
		}
	}
	for _, part := range []string{"index_granularity = 1024", "INDEX t_minmax t TYPE minmax GRANULARITY 1"} {
		if strings.Count(s, part) != 6 {
			t.Fatal(part)
		}
	}
	if strings.Count(s, "TTL t + INTERVAL 30 DAY") != 2 || strings.Contains(s, "'") {
		t.Fatal(s)
	}
	for _, part := range []string{"ORDER BY (cluster_id, toMonday(t), namespace, workload, t)", "ORDER BY (cluster_id, toStartOfHour(t), namespace, workload, pod, t)", "hist        SimpleAggregateFunction(sumMap, Map(String, Float64))"} {
		if !strings.Contains(s, part) {
			t.Fatal(part)
		}
	}
	add := WideTIndexAddSQL("k8s_wl_1m")
	if !strings.Contains(add, "ADD INDEX IF NOT EXISTS t_minmax t TYPE minmax") || !strings.Contains(add, "MATERIALIZE INDEX t_minmax") || !strings.Contains(WideTIndexPresentSQL(), "'k8s_pod_1h'") {
		t.Fatal(add)
	}
	v := WideViewsSQL()
	if strings.Count(v, "CREATE MATERIALIZED VIEW IF NOT EXISTS") != 6 || strings.Count(v, "FROM k8s_pod_cycle") != 6 || !strings.Contains(v, "GROUP BY ts, cluster_id, namespace, workload") {
		t.Fatal(v)
	}
	if contains(Views(), "k8s_wl_1m_mv") {
		t.Fatal("wide must not trigger backfill")
	}
}
func TestSourceMonitorViewsReadRawAndBackfillBoundedPartitions(t *testing.T) {
	v := ViewsSQL()
	if strings.Count(v, "CREATE MATERIALIZED VIEW IF NOT EXISTS") != 5 || strings.Count(v, "FROM k8s_samples\n") != 5 {
		t.Fatal(v)
	}
	for _, s := range []string{"k8s_samples_1m_mv TO k8s_samples_1m", "intDiv(toUInt32(toUnixTimestamp(ts)), 300) * 300", "max((ts, value)) AS v_last", "argMax(value, ts) AS last_value"} {
		if !strings.Contains(v, s) {
			t.Fatal(s)
		}
	}
	if !strings.Contains(ViewsPresentSQL(), "'k8s_pods_1h_mv'") {
		t.Fatal(ViewsPresentSQL())
	}
	fresh := BackfillSQL("c'1", "2026-10-01", 1, 14)
	if len(fresh) != 5 || !strings.HasPrefix(fresh[0], "INSERT INTO k8s_samples_1m") {
		t.Fatal(fresh)
	}
	for _, q := range fresh {
		for _, s := range []string{"cluster_id = 'c\\'1' AND sample_date = '2026-10-01'", "max_threads = 1", "max_memory_usage = 402653184", "max_insert_threads = 1"} {
			if !strings.Contains(q, s) {
				t.Fatal(q)
			}
		}
		if strings.Contains(q, "GROUP BY") {
			t.Fatal(q)
		}
	}
	old := BackfillSQL("c1", "2026-09-20", 12, 14)
	if len(old) != 3 || strings.Fields(old[0])[2] != "k8s_samples_5m" || strings.Fields(old[1])[2] != "k8s_samples_1h" || strings.Fields(old[2])[2] != "k8s_pods_1h" {
		t.Fatal(old)
	}
	if !strings.Contains(ExpiredRawPartitionsSQL(14), "today() - 2") || DropRawPartitionSQL("a'b") != "ALTER TABLE k8s_samples DROP PARTITION ID 'a\\'b'" {
		t.Fatal("raw partition")
	}
}
func TestSourceMonitorTTLAndPurgeEveryTable(t *testing.T) {
	a := AlterTTLSQL(0)
	if !strings.Contains(a, "k8s_events MODIFY TTL event_date + INTERVAL 1 DAY") || !strings.Contains(a, "k8s_samples_1h MODIFY TTL t + INTERVAL 1 DAY") || strings.Count(a, "SETTINGS materialize_ttl_after_modify = 0") != 12 {
		t.Fatal(a)
	}
	b := AlterTTLSQL(30)
	for _, p := range []string{"k8s_samples MODIFY TTL sample_date + INTERVAL 2 DAY", "k8s_samples_5m MODIFY TTL t + INTERVAL 14 DAY", "k8s_samples_1h MODIFY TTL t + INTERVAL 30 DAY"} {
		if !strings.Contains(b, p) {
			t.Fatal(p)
		}
	}
	before := "2026-09-01"
	purges := PurgeClusterSQL("c'1", &before)
	if len(purges) != 13 {
		t.Fatal(len(purges))
	}
	for _, q := range purges {
		if !strings.Contains(q, "cluster_id = 'c\\'1'") {
			t.Fatal(q)
		}
	}
	if !strings.Contains(purges[0], "sample_date < '2026-09-01'") || !strings.Contains(purges[2], "toDate(t) < '2026-09-01'") || strings.Contains(PurgeClusterSQL("c1", nil)[0], "sample_date <") {
		t.Fatal(purges)
	}
	if SQLStr("a'b\\c\nd") != "'a\\'b\\\\c\\nd'" {
		t.Fatal("literal escape")
	}
}
