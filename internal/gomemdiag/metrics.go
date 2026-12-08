package gomemdiag

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strconv"
)

// BackgroundQuerier is satisfied by the existing actual usage.ClickHouse. The
// host supplies that borrowed client; this leaf never discovers an endpoint.
type BackgroundQuerier interface {
	QueryRowsBackground(context.Context, string, bool) ([]any, bool, error)
}
type Metric struct {
	Name  string  `json:"name"`
	Value float64 `json:"value"`
}
type Extra struct {
	Status  string   `json:"status"`
	Metrics []Metric `json:"metrics,omitempty"`
}

// Fixed finite scalar gauges only. The whole UNION is bounded; no user tables,
// descriptions, query text, query logs, file paths or server actions are read.
const MemoryMetricsSQL = `SELECT metric, value FROM (
 SELECT concat('async.', metric) AS metric, toFloat64(value) AS value
 FROM system.asynchronous_metrics
 WHERE metric IN ('jemalloc.allocated','jemalloc.active','jemalloc.resident','jemalloc.mapped','jemalloc.retained','jemalloc.metadata','MemoryResident','MemoryVirtual','MemoryCode','MemoryShared','MemoryDataAndStack','MemoryThreadStacksResident','MemoryThreadStacksVirtual')
 UNION ALL
 SELECT concat('current.', metric) AS metric, toFloat64(value) AS value
 FROM system.metrics
 WHERE metric IN ('MemoryTracking','MemoryTrackingUncorrected','MarkCacheBytes','UncompressedCacheBytes','CompiledExpressionCacheBytes','QueryCacheBytes')
) ORDER BY metric LIMIT 32`

var allowedMetrics = map[string]bool{
	"async.jemalloc.allocated": true, "async.jemalloc.active": true, "async.jemalloc.resident": true, "async.jemalloc.mapped": true, "async.jemalloc.retained": true, "async.jemalloc.metadata": true,
	"async.MemoryResident": true, "async.MemoryVirtual": true, "async.MemoryCode": true, "async.MemoryShared": true, "async.MemoryDataAndStack": true, "async.MemoryThreadStacksResident": true, "async.MemoryThreadStacksVirtual": true,
	"current.MemoryTracking": true, "current.MemoryTrackingUncorrected": true, "current.MarkCacheBytes": true, "current.UncompressedCacheBytes": true, "current.CompiledExpressionCacheBytes": true, "current.QueryCacheBytes": true,
}

func ReadClickHouse(ctx context.Context, q BackgroundQuerier) Extra {
	if q == nil {
		return Extra{Status: "unavailable"}
	}
	rows, ran, err := q.QueryRowsBackground(ctx, MemoryMetricsSQL, false)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return Extra{Status: "canceled"}
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return Extra{Status: "deadline"}
		}
		return Extra{Status: "unavailable"}
	}
	if !ran {
		return Extra{Status: "parked_or_unavailable"}
	}
	if len(rows) > len(allowedMetrics) {
		return Extra{Status: "invalid"}
	}
	out := Extra{Status: "sampled"}
	seen := map[string]bool{}
	for _, row := range rows {
		fields, ok := row.(map[string]any)
		if !ok || len(fields) != 2 {
			return Extra{Status: "invalid"}
		}
		name, ok := fields["metric"].(string)
		if !ok || !allowedMetrics[name] || seen[name] {
			return Extra{Status: "invalid"}
		}
		seen[name] = true
		var value float64
		switch x := fields["value"].(type) {
		case json.Number:
			value, err = strconv.ParseFloat(string(x), 64)
		case float64:
			value = x
		default:
			return Extra{Status: "invalid"}
		}
		if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
			return Extra{Status: "invalid"}
		}
		out.Metrics = append(out.Metrics, Metric{name, value})
	}
	return out
}
