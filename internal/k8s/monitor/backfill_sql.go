package monitor

import "fmt"

const backfillJournal = "k8s_backfill_v2"
const backfillLimits = "\nSETTINGS max_threads = 1, max_insert_threads = 1, max_memory_usage = 402653184, max_block_size = 8192, max_insert_block_size = 65536, min_insert_block_size_rows = 65536, min_insert_block_size_bytes = 16777216, optimize_on_insert = 1"

func BackfillSQL(cluster, date string, age int64, retention uint32) []string {
	return backfillWhere("\nFROM k8s_samples\nWHERE cluster_id = "+SQLStr(cluster)+" AND sample_date = "+SQLStr(date), age, retention, nil)
}
func topupStatements(cluster, date string, age int64, retention uint32, uptoMS uint64, afterT *uint64) []string {
	return backfillWhere(fmt.Sprintf("\nFROM k8s_samples\nWHERE cluster_id = %s AND sample_date = %s AND toUnixTimestamp64Milli(ts) < %d", SQLStr(cluster), SQLStr(date), uptoMS), age, retention, afterT)
}
func backfillWhere(filter string, age int64, retention uint32, afterT *uint64) []string {
	newer := func(grain int64) string {
		if afterT != nil {
			return fmt.Sprintf(" AND %s > toDateTime(%d)", BucketExpr("ts", grain), *afterT)
		}
		return ""
	}
	out := []string{}
	for _, r := range Rollups {
		if age <= int64(KeepDays(r.KeepDays, retention)) {
			out = append(out, fmt.Sprintf("INSERT INTO %s\nSELECT %s AS t, cluster_id, namespace, workload, metric, pod, cityHash64(labels) AS series, labels, value AS v_min, value AS v_max, value AS v_sum, toUInt64(1) AS n, (ts, value) AS v_last%s%s%s", r.Table, BucketExpr("ts", r.Grain), filter, newer(r.Grain), backfillLimits))
		}
	}
	if age <= int64(LatestKeepDays) {
		out = append(out, fmt.Sprintf("INSERT INTO %s\nSELECT cluster_id, namespace, workload, metric, pod, cityHash64(labels) AS series, labels, ts AS last_ts, value AS last_value%s%s", LatestTable, filter, backfillLimits))
	}
	out = append(out, fmt.Sprintf("INSERT INTO %s\nSELECT %s AS t, cluster_id, namespace, workload, pod, toUInt64(1) AS n, ts AS last%s%s%s", PodsTable, BucketExpr("ts", 3600), filter, newer(3600), backfillLimits))
	return out
}
