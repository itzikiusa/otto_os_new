package telemetry

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestSourceSpanRejectsContentAndInvalidNumbers(t *testing.T) {
	s := NewSpanRecord("http.server", "server", 12)
	if e := s.Validate(); e != nil {
		t.Fatal(e)
	}
	s.Attributes["prompt"] = "secret"
	if e := s.Validate(); e == nil {
		t.Fatal("content accepted")
	}
	s.Attributes = map[string]any{}
	s.DurationMS = math.Inf(1)
	if e := s.Validate(); e == nil {
		t.Fatal("infinite duration accepted")
	}
	s.DurationMS = 1
	s.TraceID = strings.Repeat("0", 32)
	if e := s.Validate(); e == nil {
		t.Fatal("zero id accepted")
	}
}
func spanWire(t *testing.T, s SpanRecord) map[string]json.RawMessage {
	t.Helper()
	b, e := json.Marshal(s)
	if e != nil {
		t.Fatal(e)
	}
	var out map[string]json.RawMessage
	if e = json.Unmarshal(b, &out); e != nil {
		t.Fatal(e)
	}
	return out
}
func withNano(t *testing.T, s SpanRecord, raw string) []byte {
	t.Helper()
	v := spanWire(t, s)
	v["start_unix_nano"] = json.RawMessage(raw)
	b, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	return b
}
func TestSourceNanosecondsAcceptDecimalString(t *testing.T) {
	s := NewSpanRecord("http.server", "server", 1)
	got, e := DecodeSpanRecord(withNano(t, s, fmt.Sprintf("%q", fmt.Sprint(time.Now().UnixNano()))))
	if e != nil {
		t.Fatal(e)
	}
	if e := got.Validate(); e != nil {
		t.Fatal(e)
	}
}
func TestSpanStrictNumericKindsUnsignedNanosecondsAndUnknowns(t *testing.T) {
	s := NewSpanRecord("http.server", "server", 1)
	for _, raw := range []string{`0`, `1`, `18446744073709551615`, `"0"`, `"+1"`, `"001"`, `"18446744073709551615"`} {
		got, e := DecodeSpanRecord(withNano(t, s, raw))
		if e != nil {
			t.Fatal(raw, e)
		}
		if raw == `18446744073709551615` || raw == `"18446744073709551615"` {
			if got.StartUnixNano != math.MaxUint64 {
				t.Fatal(raw, got)
			}
		}
	}
	for _, raw := range []string{`-0`, `-1`, `1.0`, `1e0`, `18446744073709551616`, `"-0"`, `"-1"`, `"1.0"`, `" 1"`, `"1 "`, `"18446744073709551616"`, `true`, `null`, `[]`, `{}`} {
		if got, e := DecodeSpanRecord(withNano(t, s, raw)); e == nil || !strings.Contains(e.Error(), "nanoseconds must be a nonnegative integer or decimal string") {
			t.Fatal(raw, got, e)
		}
	}
	valid := spanWire(t, s)
	for _, key := range []string{"trace_id", "span_id", "name", "component", "kind", "start_unix_nano", "duration_ms", "status"} {
		fields := spanWire(t, s)
		delete(fields, key)
		b, _ := json.Marshal(fields)
		if _, e := DecodeSpanRecord(b); e == nil || !strings.Contains(e.Error(), "missing field `"+key+"`") {
			t.Fatal(key, e)
		}
	}
	delete(valid, "parent_span_id")
	delete(valid, "attributes")
	b, _ := json.Marshal(valid)
	got, e := DecodeSpanRecord(b)
	if e != nil || got.ParentSpanID != nil || len(got.Attributes) != 0 {
		t.Fatal(got, e)
	}
	for _, field := range []string{"trace_id", "span_id", "name", "component", "kind", "duration_ms", "status", "attributes"} {
		fields := spanWire(t, s)
		fields[field] = json.RawMessage(`null`)
		b, _ := json.Marshal(fields)
		if _, e := DecodeSpanRecord(b); e == nil {
			t.Fatal(field, "null accepted")
		}
	}
	if _, e := DecodeSpanRecord([]byte(`{"future" [malformed`)); e == nil || !strings.Contains(e.Error(), "unknown field `future`") {
		t.Fatal("unknown checked too late", e)
	}
	if _, e := DecodeSpanRecord([]byte(`{"trace_id":"a","trace_id" [malformed`)); e == nil || !strings.Contains(e.Error(), "duplicate field `trace_id`") {
		t.Fatal(e)
	}
	if _, e := DecodeSpanRecord([]byte(`{"trace_id":false,"future" [malformed`)); e == nil || !strings.Contains(e.Error(), "expected a string") {
		t.Fatal(e)
	}
	fields := spanWire(t, s)
	fields["attributes"] = json.RawMessage(`{"otto.items":"\ud800"}`)
	b, _ = json.Marshal(fields)
	if _, e := DecodeSpanRecord(b); e == nil {
		t.Fatal("invalid Unicode retained")
	}
	// Deserialization and validation are separate: safe metadata validation is explicit.
	fields = spanWire(t, s)
	fields["name"] = json.RawMessage(`"private text"`)
	b, _ = json.Marshal(fields)
	got, e = DecodeSpanRecord(b)
	if e != nil {
		t.Fatal(e)
	}
	if e := got.Validate(); e == nil || e.Error() != "invalid operation metadata" {
		t.Fatal(e)
	}
}
func TestSpanValidationExactMessagesAndSaturatingWindow(t *testing.T) {
	now := uint64(time.Now().UnixNano())
	base := NewSpanRecord("http.server", "server", 0)
	base.StartUnixNano = now
	for _, c := range []struct {
		name, want string
		edit       func(*SpanRecord)
	}{
		{"zeroTrace", "invalid trace/span ID", func(s *SpanRecord) { s.TraceID = strings.Repeat("0", 32) }}, {"upperTrace", "invalid trace/span ID", func(s *SpanRecord) { s.TraceID = strings.Repeat("A", 32) }}, {"shortSpan", "invalid trace/span ID", func(s *SpanRecord) { s.SpanID = "1" }}, {"zeroParent", "invalid trace/span ID", func(s *SpanRecord) { p := strings.Repeat("0", 16); s.ParentSpanID = &p }},
		{"nameSpace", "invalid operation metadata", func(s *SpanRecord) { s.Name = "private name" }}, {"name97", "invalid operation metadata", func(s *SpanRecord) { s.Name = strings.Repeat("a", 97) }}, {"componentUpper", "invalid operation metadata", func(s *SpanRecord) { s.Component = "Server" }}, {"emptyComponent", "invalid operation metadata", func(s *SpanRecord) { s.Component = "" }}, {"badKind", "invalid operation metadata", func(s *SpanRecord) { s.Kind = "request" }}, {"badStatus", "invalid operation metadata", func(s *SpanRecord) { s.Status = "success" }},
		{"durationNegative", "invalid span duration", func(s *SpanRecord) { s.DurationMS = -1 }}, {"durationLarge", "invalid span duration", func(s *SpanRecord) { s.DurationMS = 3600001 }}, {"durationNaN", "invalid span duration", func(s *SpanRecord) { s.DurationMS = math.NaN() }}, {"durationInf", "invalid span duration", func(s *SpanRecord) { s.DurationMS = math.Inf(-1) }},
		{"old", "span timestamp outside ingestion window", func(s *SpanRecord) { s.StartUnixNano = now - 86400000000000 - 1 }}, {"future", "span timestamp outside ingestion window", func(s *SpanRecord) { s.StartUnixNano = now + 60000000000 + 1 }},
		{"attributes13", "too many attributes", func(s *SpanRecord) {
			s.Attributes = map[string]any{}
			for i := 0; i < 13; i++ {
				s.Attributes[fmt.Sprint(i)] = nil
			}
		}}, {"privateAttribute", "attribute is not in the telemetry allowlist: prompt", func(s *SpanRecord) { s.Attributes = map[string]any{"prompt": "secret"} }},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := base
			c.edit(&s)
			if e := s.ValidateAt(now); e == nil || e.Error() != c.want {
				t.Fatal(e, c.want)
			}
		})
	}
	for _, ts := range []uint64{now - 86400000000000, now + 60000000000} {
		s := base
		s.StartUnixNano = ts
		if e := s.ValidateAt(now); e != nil {
			t.Fatal(ts, e)
		}
	}
	for _, v := range []struct{ now, stamp uint64 }{{0, 0}, {0, 60000000000}, {math.MaxUint64, math.MaxUint64}, {math.MaxUint64, math.MaxUint64 - 86400000000000}} {
		s := base
		s.StartUnixNano = v.stamp
		if e := s.ValidateAt(v.now); e != nil {
			t.Fatal(v, e)
		}
	}
	for _, kind := range []string{"client", "server", "internal", "producer", "consumer"} {
		s := base
		s.Kind = kind
		if e := s.ValidateAt(now); e != nil {
			t.Fatal(kind, e)
		}
	}
	for _, status := range []string{"ok", "error", "unset", "cancelled"} {
		s := base
		s.Status = status
		if e := s.ValidateAt(now); e != nil {
			t.Fatal(status, e)
		}
	}
	for _, duration := range []float64{0, math.Copysign(0, -1), 3600000} {
		s := base
		s.DurationMS = duration
		if e := s.ValidateAt(now); e != nil {
			t.Fatal(duration, e)
		}
	}
}
func TestSpanAttributeAllowlistPreservesJSONNumberKinds(t *testing.T) {
	now := uint64(time.Now().UnixNano())
	s := NewSpanRecord("http.server", "server", 1)
	s.StartUnixNano = now
	for _, c := range []struct {
		key       string
		good, bad []any
	}{
		{"http.request.method", []any{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"}, []any{"get", "CONNECT", true}},
		{"http.response.status_code", []any{uint64(100), uint64(599), json.Number("200")}, []any{float64(200), json.Number("200.0"), json.Number("2e2"), json.Number("-0"), "200", uint64(99), uint64(600), nil}},
		{"http.route", []any{"/api/v1/repos/{id}", "/a_*:9-"}, []any{"/secret?token=x", "/a.b", "/路径", "relative", strings.Repeat("/", 193)}},
		{"otto.lane", []any{"interactive", "background", "default", "foreground", "read", "write", "int", "bg", "long"}, []any{"urgent", "private-project", 1}},
		{"otto.phase", []any{"queue", "request", "decode", "render", "import", "navigation", "work"}, []any{"done", "private text", nil}},
		{"otto.cpu.percent", []any{float64(0), float64(1e9), uint64(80), json.Number("1.5")}, []any{float64(-1), float64(1e9 + 1), math.NaN(), math.Inf(1), "80"}},
		{"otto.rss.mb", []any{float64(0), float64(1e9), json.Number("10")}, []any{float64(-1), float64(1e9 + 1), nil}},
		{"otto.items", []any{float64(0), float64(1e9), json.Number("3.0")}, []any{true, "3", map[string]any{}}},
	} {
		for _, v := range c.good {
			s.Attributes = map[string]any{c.key: v}
			if e := s.ValidateAt(now); e != nil {
				t.Fatal(c.key, v, e)
			}
		}
		for _, v := range c.bad {
			s.Attributes = map[string]any{c.key: v}
			if e := s.ValidateAt(now); e == nil || e.Error() != "attribute is not in the telemetry allowlist: "+c.key {
				t.Fatal(c.key, v, e)
			}
		}
	}
	// Materializing JSON Value retains integer vs floating-point variants.
	fields := spanWire(t, s)
	fields["attributes"] = json.RawMessage(`{"http.response.status_code":200.0}`)
	b, _ := json.Marshal(fields)
	decoded, e := DecodeSpanRecord(b)
	if e != nil {
		t.Fatal(e)
	}
	if e := decoded.ValidateAt(now); e == nil {
		t.Fatal("f64 status became u64")
	}
	fields["attributes"] = json.RawMessage(`{"http.response.status_code":200}`)
	b, _ = json.Marshal(fields)
	decoded, e = DecodeSpanRecord(b)
	if e != nil {
		t.Fatal(e)
	}
	if e := decoded.ValidateAt(now); e != nil {
		t.Fatal(e)
	}
}
func TestSpanConstructorAndSourceSerialization(t *testing.T) {
	before := uint64(time.Now().UnixNano())
	s := NewSpanRecord("phase", "server", 12.5)
	after := uint64(time.Now().UnixNano())
	if !ValidID(s.TraceID, 32) || !ValidID(s.SpanID, 16) || s.TraceID[12] != '4' || s.SpanID[12] != '4' {
		t.Fatal(s)
	}
	if s.StartUnixNano < before-12500000 || s.StartUnixNano > after-12500000 || s.ParentSpanID != nil || s.Kind != "internal" || s.Status != "ok" || len(s.Attributes) != 0 {
		t.Fatal(s)
	}
	for _, duration := range []float64{math.Inf(1), math.MaxFloat64} {
		if got := NewSpanRecord("phase", "server", duration); got.StartUnixNano != 0 {
			t.Fatal(got)
		}
	}
	for _, duration := range []float64{math.NaN(), -1} {
		start := uint64(time.Now().UnixNano())
		got := NewSpanRecord("phase", "server", duration)
		end := uint64(time.Now().UnixNano())
		if got.StartUnixNano < start || got.StartUnixNano > end {
			t.Fatal(got)
		}
	}
	fields := spanWire(t, SpanRecord{})
	if string(fields["attributes"]) != "{}" || string(fields["parent_span_id"]) != "null" || string(fields["duration_ms"]) != "0.0" {
		t.Fatal(fields)
	}
	s.DurationMS = math.Inf(1)
	fields = spanWire(t, s)
	if string(fields["duration_ms"]) != "null" {
		t.Fatal(fields)
	}
	s.DurationMS = 1
	s.Attributes = map[string]any{"otto.items": json.Number("1.0")}
	b, e := json.Marshal(s)
	if e != nil {
		t.Fatal(e)
	}
	if !bytes.Contains(b, []byte(`"duration_ms":1.0`)) || !bytes.Contains(b, []byte(`"otto.items":1.0`)) {
		t.Fatal(string(b))
	}
	decoded, e := DecodeSpanRecord(b)
	if e != nil {
		t.Fatal(e)
	}
	if !reflect.DeepEqual(decoded.Attributes, s.Attributes) {
		t.Fatal(decoded.Attributes, s.Attributes)
	}
}
