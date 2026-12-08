package k8s

import "strings"

const (
	MonitorSamples1M   = "k8s_samples_1m"
	MonitorSamples5M   = "k8s_samples_5m"
	MonitorSamples1H   = "k8s_samples_1h"
	MonitorPods1H      = "k8s_pods_1h"
	MonitorLatest      = "k8s_latest"
	MonitorWorkloads1M = "k8s_wl_1m"
	MonitorWidePods1M  = "k8s_pod_1m"
	MonitorWorkloads5M = "k8s_wl_5m"
	MonitorWidePods5M  = "k8s_pod_5m"
	MonitorWorkloads1H = "k8s_wl_1h"
	MonitorWidePods1H  = "k8s_pod_1h"
)

// MonitorSQLString escapes monitoring storage strings using ClickHouse literals.
func MonitorSQLString(s string) string {
	return "'" + strings.NewReplacer("\\", "\\\\", "'", "\\'", "\n", "\\n").Replace(s) + "'"
}

// MonitorPurgeSQL includes historical monitoring tables even in editions without a collector.
func MonitorPurgeSQL(cluster string, before *string) []string {
	mk := func(table, date string) string {
		q := "DELETE FROM " + table + " WHERE cluster_id = " + MonitorSQLString(cluster)
		if before != nil {
			q += " AND " + date + " < " + MonitorSQLString(*before)
		}
		return q
	}
	v := []string{mk("k8s_samples", "sample_date"), mk("k8s_events", "event_date")}
	for _, table := range [...]string{MonitorSamples1M, MonitorSamples5M, MonitorSamples1H} {
		v = append(v, mk(table, "toDate(t)"))
	}
	v = append(v, mk(MonitorPods1H, "toDate(t)"), mk(MonitorLatest, "toDate(last_ts)"))
	for _, table := range [...]string{MonitorWorkloads1M, MonitorWidePods1M, MonitorWorkloads5M, MonitorWidePods5M, MonitorWorkloads1H, MonitorWidePods1H} {
		v = append(v, mk(table, "toDate(t)"))
	}
	return v
}
