package mcp

import "otto/internal/mcp/valuejson"

// Source distinguishes its three f64 metrics from integer counters even when
// the metric is integral. Marshal through Value preserves that wire kind.
func (s ToolStats) MarshalJSON() ([]byte, error) {
	return valuejson.Marshal(map[string]any{
		"server_id": s.ServerID, "server_name": s.ServerName, "tool": s.Tool,
		"calls": s.Calls, "errors": s.Errors, "error_rate": s.ErrorRate,
		"avg_latency_ms": s.AverageLatencyMS, "max_latency_ms": s.MaxLatencyMS,
		"total_bytes": s.TotalBytes, "avg_bytes": s.AverageBytes, "last_called_at": s.LastCalledAt,
	})
}
