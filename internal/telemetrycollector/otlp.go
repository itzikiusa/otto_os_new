package telemetrycollector

import (
	"encoding/json"
	"math"
	"otto/internal/telemetry"
	"sort"
	"strconv"
)

const cancelledSuffix = " [cancelled]"

func uintText(n uint64) string { return strconv.FormatUint(n, 10) }
func resource() map[string]any {
	return map[string]any{"attributes": []any{map[string]any{"key": "service.name", "value": map[string]any{"stringValue": "otto"}}}}
}
func otlpAttributes(s telemetry.SpanRecord) []any {
	out := []any{map[string]any{"key": "otto.component", "value": map[string]any{"stringValue": s.Component}}}
	keys := make([]string, 0, len(s.Attributes))
	for k := range s.Attributes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := s.Attributes[k]
		value := map[string]any{}
		if text, ok := v.(string); ok {
			value["stringValue"] = text
		} else {
			n := 0.0
			switch v := v.(type) {
			case json.Number:
				n, _ = v.Float64()
			case float64:
				n = v
			case int:
				n = float64(v)
			case int64:
				n = float64(v)
			case uint64:
				n = float64(v)
			}
			if math.IsInf(n, 0) || math.IsNaN(n) {
				value["doubleValue"] = nil
			} else {
				value["doubleValue"] = n
			}
		}
		out = append(out, map[string]any{"key": k, "value": value})
	}
	return out
}
func otlpTraces(spans []telemetry.SpanRecord) map[string]any {
	rows := make([]any, 0, len(spans))
	for _, s := range spans {
		attrs := otlpAttributes(s)
		attrs = append(attrs, map[string]any{"key": "otto.status", "value": map[string]any{"stringValue": s.Status}})
		name := s.Name
		if s.Status == "cancelled" {
			name += cancelledSuffix
		}
		parent := ""
		if s.ParentSpanID != nil {
			parent = *s.ParentSpanID
		}
		kind := 1
		switch s.Kind {
		case "server":
			kind = 2
		case "client":
			kind = 3
		case "producer":
			kind = 4
		case "consumer":
			kind = 5
		}
		code, message := 0, s.Status
		switch s.Status {
		case "error":
			code = 2
			message = ""
		case "ok":
			code = 1
			message = ""
		}
		duration := floatU64(s.DurationMS * 1e6)
		end := s.StartUnixNano + duration
		if end < s.StartUnixNano {
			end = ^uint64(0)
		}
		rows = append(rows, map[string]any{"traceId": s.TraceID, "spanId": s.SpanID, "parentSpanId": parent, "name": name, "kind": kind, "startTimeUnixNano": uintText(s.StartUnixNano), "endTimeUnixNano": uintText(end), "attributes": attrs, "status": map[string]any{"code": code, "message": message}})
	}
	return map[string]any{"resourceSpans": []any{map[string]any{"resource": resource(), "scopeSpans": []any{map[string]any{"scope": map[string]any{"name": "otto.telemetry", "version": "1"}, "spans": rows}}}}}
}
func otlpErrors(spans []telemetry.SpanRecord) map[string]any {
	rows := []any{}
	for _, s := range spans {
		if s.Status != "error" {
			continue
		}
		rows = append(rows, map[string]any{"timeUnixNano": uintText(s.StartUnixNano), "severityNumber": 17, "severityText": "ERROR", "body": map[string]any{"stringValue": "operation.error"}, "traceId": s.TraceID, "spanId": s.SpanID, "attributes": otlpAttributes(s)})
	}
	return map[string]any{"resourceLogs": []any{map[string]any{"resource": resource(), "scopeLogs": []any{map[string]any{"scope": map[string]any{"name": "otto.telemetry"}, "logRecords": rows}}}}}
}
func otlpMetrics(points []telemetry.ResourcePoint) map[string]any {
	metrics := []any{}
	for _, p := range points {
		for _, g := range []struct {
			name, unit string
			value      *float64
		}{{"otto.process.cpu", "%", p.CPUPercent}, {"otto.process.rss", "MiBy", p.RSSMB}, {"otto.host.load", "1", p.HostLoad}} {
			if g.value == nil {
				continue
			}
			metrics = append(metrics, map[string]any{"name": g.name, "unit": g.unit, "gauge": map[string]any{"dataPoints": []any{map[string]any{"timeUnixNano": uintText(uint64(p.Timestamp) * 1000000000), "asDouble": jsonFloat(*g.value), "attributes": []any{map[string]any{"key": "otto.process", "value": map[string]any{"stringValue": p.Process}}}}}}})
		}
	}
	return map[string]any{"resourceMetrics": []any{map[string]any{"resource": resource(), "scopeMetrics": []any{map[string]any{"scope": map[string]any{"name": "otto.resources"}, "metrics": metrics}}}}}
}
func spanStatus(code string, otto *string) string {
	if otto != nil {
		switch *otto {
		case "ok", "error", "cancelled", "unset":
			return *otto
		}
	}
	switch code {
	case "Error", "STATUS_CODE_ERROR":
		return "error"
	case "Ok", "STATUS_CODE_OK":
		return "ok"
	}
	return "unset"
}
func logBody(scope, body string, severity int, text string, attrs []any) map[string]any {
	return map[string]any{"resourceLogs": []any{map[string]any{"resource": resource(), "scopeLogs": []any{map[string]any{"scope": map[string]any{"name": scope}, "logRecords": []any{map[string]any{"timeUnixNano": uintText(telemetry.NowNanos()), "severityNumber": severity, "severityText": text, "body": map[string]any{"stringValue": body}, "attributes": attrs}}}}}}}
}
func otlpSpike(p telemetry.ResourcePoint) map[string]any {
	cpu, rss := 0.0, 0.0
	if p.CPUPercent != nil {
		cpu = *p.CPUPercent
	}
	if p.RSSMB != nil {
		rss = *p.RSSMB
	}
	return logBody("otto.resources", "resource.spike", 13, "WARN", []any{map[string]any{"key": "otto.process", "value": map[string]any{"stringValue": p.Process}}, map[string]any{"key": "otto.cpu.percent", "value": map[string]any{"doubleValue": jsonFloat(cpu)}}, map[string]any{"key": "otto.rss.mb", "value": map[string]any{"doubleValue": jsonFloat(rss)}}})
}
func otlpProfile(p telemetry.NativeProfile) map[string]any {
	return logBody("otto.profiles", "profile.captured", 9, "INFO", []any{map[string]any{"key": "otto.profile.format", "value": map[string]any{"stringValue": p.Format}}, map[string]any{"key": "otto.profile.duration_seconds", "value": map[string]any{"intValue": uintText(uint64(p.DurationSeconds))}}, map[string]any{"key": "otto.profile.frame_count", "value": map[string]any{"intValue": uintText(uint64(len(p.Frames)))}}})
}

// serde_json::json! retains the field and converts nonfinite f64 to null.
func jsonFloat(value float64) any {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return nil
	}
	return value
}
