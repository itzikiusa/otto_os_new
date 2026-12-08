package telemetrycollector

import (
	"sort"

	"otto/internal/telemetry"
)

type measuredOperation uint8

const (
	unmeasuredOperation measuredOperation = iota
	measuredWorkflowRun
	measuredRedisQuery
)

func operationForMetric(span telemetry.SpanRecord) measuredOperation {
	if span.ParentSpanID == nil || len(span.Attributes) != 0 {
		return unmeasuredOperation
	}
	switch {
	case span.Name == "workflows.run" && span.Component == "workflows" && span.Kind == "internal":
		if span.Status == "ok" || span.Status == "error" || span.Status == "cancelled" {
			return measuredWorkflowRun
		}
	case span.Name == "plugin.connectors.redis.query" && span.Component == "database" && span.Kind == "client":
		if span.Status == "ok" || span.Status == "error" {
			return measuredRedisQuery
		}
	}
	return unmeasuredOperation
}

type operationHistogram struct{ scope, name, component string }

var workflowRunHistogram = operationHistogram{"otto.workflows", "otto.workflows.run.duration", "workflows"}
var redisQueryHistogram = operationHistogram{"otto.connectors", "otto.connectors.redis.query.duration", "database"}

type workflowMetricWindow struct {
	consent uint64
	lastEnd uint64
}

func (w *workflowMetricWindow) advance(consent uint64, now int64, spans []telemetry.SpanRecord) (uint64, uint64) {
	// Aggregate each outcome once per accepted batch. Runs may overlap, so
	// their individual runtime intervals cannot be delta intervals.
	end := uint64(max(now, 1))
	start := w.lastEnd
	if start == 0 || w.consent != consent {
		start = end - 1
		for _, span := range spans {
			start = min(start, span.StartUnixNano)
		}
	}
	end = max(end, start+1)
	w.consent, w.lastEnd = consent, end
	return start, end
}

func otlpOperationMetrics(spans []telemetry.SpanRecord, start, end uint64, instrument operationHistogram) map[string]any {
	bounds := [...]float64{10, 50, 100, 250, 500, 1000, 5000, 30000, 120000, 600000}
	type distribution struct {
		count   uint64
		sum     float64
		minimum float64
		maximum float64
		buckets [len(bounds) + 1]uint64
	}
	outcomes := map[string]*distribution{
		"ok": {}, "error": {}, "cancelled": {},
	}
	for _, span := range spans {
		d := outcomes[span.Status]
		if d.count == 0 {
			d.minimum = span.DurationMS
		}
		d.count++
		d.sum += span.DurationMS
		d.minimum = min(d.minimum, span.DurationMS)
		d.maximum = max(d.maximum, span.DurationMS)
		d.buckets[sort.SearchFloat64s(bounds[:], span.DurationMS)]++
	}
	points := make([]any, 0, len(outcomes))
	for _, status := range []string{"ok", "error", "cancelled"} {
		d := outcomes[status]
		if d.count == 0 {
			continue
		}
		buckets := make([]string, len(d.buckets))
		for i, n := range d.buckets {
			buckets[i] = uintText(n)
		}
		points = append(points, map[string]any{
			"startTimeUnixNano": uintText(start), "timeUnixNano": uintText(end),
			"count": uintText(d.count), "sum": d.sum, "min": d.minimum, "max": d.maximum,
			"explicitBounds": bounds, "bucketCounts": buckets,
			"attributes": []any{
				map[string]any{"key": "otto.component", "value": map[string]any{"stringValue": instrument.component}},
				map[string]any{"key": "otto.status", "value": map[string]any{"stringValue": status}},
			},
		})
	}
	return map[string]any{"resourceMetrics": []any{map[string]any{
		"resource": resource(),
		"scopeMetrics": []any{map[string]any{
			"scope": map[string]any{"name": instrument.scope},
			"metrics": []any{map[string]any{
				"name": instrument.name, "unit": "ms",
				"histogram": map[string]any{"aggregationTemporality": 1, "dataPoints": points},
			}},
		}},
	}}}
}
