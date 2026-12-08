package telemetrycollector

import (
	"encoding/json"
	"fmt"
	"otto/internal/telemetry"
)

func collectorConfiguration(clickhouse string, c telemetry.Config, otlp, health, metrics uint16) ([]byte, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	client, err := localClient(clickhouse)
	if err != nil {
		return nil, err
	}
	client.CloseIdleConnections()
	exporters := map[string]any{}
	for _, signal := range []struct {
		name string
		days uint32
	}{{"traces", c.TracesDays}, {"logs", c.LogsDays}, {"metrics", c.MetricsDays}} {
		exporters["clickhouse/"+signal.name] = map[string]any{"endpoint": clickhouse, "database": "otto_telemetry", "create_schema": true, "ttl": fmt.Sprintf("%dh", signal.days*24), "async_insert": true, "compress": "none", "timeout": "5s", "connection_params": map[string]string{"max_open_conns": "2", "max_idle_conns": "1"}, "sending_queue": map[string]any{"enabled": true, "num_consumers": 1, "queue_size": 16384, "sizer": "items", "batch": map[string]any{"min_size": 2048, "max_size": 8192, "flush_timeout": "10s", "sizer": "items"}}, "retry_on_failure": map[string]any{"enabled": true, "initial_interval": "1s", "max_interval": "4s", "max_elapsed_time": "6s"}}
	}
	pipelines := map[string]any{}
	for _, signal := range []string{"traces", "logs", "metrics"} {
		pipelines[signal] = map[string]any{"receivers": []string{"otlp"}, "processors": []string{"memory_limiter"}, "exporters": []string{"clickhouse/" + signal}}
	}
	return json.Marshal(map[string]any{"receivers": map[string]any{"otlp": map[string]any{"protocols": map[string]any{"http": map[string]any{"endpoint": fmt.Sprintf("127.0.0.1:%d", otlp), "max_request_body_size": 1048576}}}}, "processors": map[string]any{"memory_limiter": map[string]any{"check_interval": "1s", "limit_mib": 192, "spike_limit_mib": 32}}, "exporters": exporters, "extensions": map[string]any{"health_check": map[string]any{"endpoint": fmt.Sprintf("127.0.0.1:%d", health)}}, "service": map[string]any{"extensions": []string{"health_check"}, "telemetry": map[string]any{"logs": map[string]any{"level": "warn", "encoding": "json"}, "metrics": map[string]any{"level": "normal", "readers": []any{map[string]any{"pull": map[string]any{"exporter": map[string]any{"prometheus": map[string]any{"host": "127.0.0.1", "port": metrics}}}}}}}, "pipelines": pipelines}})
}
