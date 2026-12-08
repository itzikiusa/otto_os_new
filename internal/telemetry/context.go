package telemetry

import (
	"context"
	"time"
)

// SpanSink is the only instrumentation dependency. Disabled scopes are real
// uninstrumented work; no global subscriber or argument/error capture exists.
type SpanSink interface {
	Enabled() bool
	Record(SpanRecord)
}
type contextKey struct{}
type frame struct {
	sink                       SpanSink
	traceID, spanID, component string
}

func Scope(ctx context.Context, sink SpanSink, parent SpanRecord) context.Context {
	return context.WithValue(ctx, contextKey{}, frame{sink: sink, traceID: parent.TraceID, spanID: parent.SpanID, component: parent.Component})
}
func child(ctx context.Context, name string) (frame, SpanRecord, bool) {
	f, ok := ctx.Value(contextKey{}).(frame)
	if !ok || f.sink == nil || !f.sink.Enabled() {
		return frame{}, SpanRecord{}, false
	}
	s := NewSpanRecord(name, f.component, 0)
	s.TraceID = f.traceID
	parent := f.spanID
	s.ParentSpanID = &parent
	return f, s, true
}

// StartClientSpan records an explicit outcome beneath the current request.
// A nil return means the operation has no enabled telemetry scope.
func StartClientSpan(ctx context.Context, name string) func(string) {
	f, span, ok := child(ctx, name)
	if !ok {
		return nil
	}
	record := f.sink.Record
	if scoped, ok := f.sink.(interface{ RecordDuringConsent() func(SpanRecord) }); ok {
		record = scoped.RecordDuringConsent()
		if record == nil {
			return nil
		}
	}
	span.Kind = "client"
	started := time.Now()
	return func(status string) {
		if f.sink.Enabled() {
			span.DurationMS = time.Since(started).Seconds() * 1000
			span.Status = status
			record(span)
		}
	}
}

func Measure[T any](ctx context.Context, name string, work func(context.Context) T) T {
	f, span, ok := child(ctx, name)
	if !ok {
		return work(ctx)
	}
	nested := f
	nested.spanID = span.SpanID
	started := time.Now()
	out := work(context.WithValue(ctx, contextKey{}, nested))
	span.DurationMS = time.Since(started).Seconds() * 1000
	span.Status = "unset"
	f.sink.Record(span)
	return out
}
func MeasureResult[T any](ctx context.Context, name string, work func(context.Context) (T, error)) (T, error) {
	f, span, ok := child(ctx, name)
	if !ok {
		return work(ctx)
	}
	nested := f
	nested.spanID = span.SpanID
	started := time.Now()
	out, e := work(context.WithValue(ctx, contextKey{}, nested))
	span.DurationMS = time.Since(started).Seconds() * 1000
	span.Status = "ok"
	if e != nil {
		span.Status = "error"
	}
	f.sink.Record(span)
	return out, e
}
