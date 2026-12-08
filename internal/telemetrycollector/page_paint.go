package telemetrycollector

import (
	"sort"

	"otto/internal/telemetry"
)

func pagePaintEndNanos(span telemetry.SpanRecord) uint64 {
	end := span.StartUnixNano + floatU64(span.DurationMS*1e6)
	if end < span.StartUnixNano {
		return ^uint64(0)
	}
	return end
}

// Only the admitted component label crosses into derived page signals.
func pagePaintAttributes(span telemetry.SpanRecord) []any {
	return []any{map[string]any{
		"key": "otto.component", "value": map[string]any{"stringValue": span.Component},
	}}
}

func otlpPagePaintMetrics(spans []telemetry.SpanRecord) map[string]any {
	bounds := []float64{16, 50, 100, 250, 1000}
	points := make([]any, 0, len(spans))
	for _, span := range spans {
		counts := []string{"0", "0", "0", "0", "0", "0"}
		counts[sort.SearchFloat64s(bounds, span.DurationMS)] = "1"
		points = append(points, map[string]any{
			"startTimeUnixNano": uintText(span.StartUnixNano),
			"timeUnixNano":      uintText(pagePaintEndNanos(span)),
			"count":             "1",
			"sum":               span.DurationMS,
			"explicitBounds":    bounds,
			"bucketCounts":      counts,
			"attributes":        pagePaintAttributes(span),
		})
	}
	return map[string]any{"resourceMetrics": []any{map[string]any{
		"resource": resource(),
		"scopeMetrics": []any{map[string]any{
			"scope": map[string]any{"name": "otto.ui"},
			"metrics": []any{map[string]any{
				"name": "otto.ui.page.paint.duration", "unit": "ms",
				"histogram": map[string]any{"aggregationTemporality": 1, "dataPoints": points},
			}},
		}},
	}}}
}

func otlpPagePaintLogs(spans []telemetry.SpanRecord) map[string]any {
	records := make([]any, 0, len(spans))
	for _, span := range spans {
		records = append(records, map[string]any{
			"timeUnixNano": uintText(pagePaintEndNanos(span)), "severityNumber": 9, "severityText": "INFO",
			"body": map[string]any{"stringValue": "ui.page.paint"},
			"attributes": append(pagePaintAttributes(span), map[string]any{
				"key": "otto.duration_ms", "value": map[string]any{"doubleValue": span.DurationMS},
			}),
		})
	}
	return map[string]any{"resourceLogs": []any{map[string]any{
		"resource": resource(),
		"scopeLogs": []any{map[string]any{
			"scope": map[string]any{"name": "otto.ui"}, "logRecords": records,
		}},
	}}}
}
