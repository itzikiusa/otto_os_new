package telemetry

import (
	"context"
	"sync"
	"time"
)

// DeferredSpan carries only normalized telemetry identity and a consent-bound
// recorder. The owner may queue it without retaining the request context.
type DeferredSpan struct {
	traceID, parentID, component, name string
	record                             func(SpanRecord)
}

func CaptureDeferredSpan(ctx context.Context, name string) *DeferredSpan {
	f, ok := ctx.Value(contextKey{}).(frame)
	if !ok || !ValidID(f.traceID, 32) || !ValidID(f.spanID, 16) || !SafeName(f.component) || !SafeName(name) {
		return nil
	}
	var record func(SpanRecord)
	switch sink := f.sink.(type) {
	case interface{ RecordDeferredDuringConsent() func(SpanRecord) }:
		record = sink.RecordDeferredDuringConsent()
	case interface{ RecordDuringConsent() func(SpanRecord) }:
		record = sink.RecordDuringConsent()
	}
	if record == nil {
		return nil
	}
	return &DeferredSpan{traceID: f.traceID, parentID: f.spanID, component: f.component, name: name, record: record}
}

// Start begins timing real execution. Completion remains in the consent
// epoch captured before enqueue, even if the user has since opted in again.
func (d *DeferredSpan) Start() func(string) {
	if d == nil {
		return nil
	}
	span := NewSpanRecord(d.name, d.component, 0)
	span.TraceID = d.traceID
	parent := d.parentID
	span.ParentSpanID = &parent
	started := time.Now()
	var once sync.Once
	return func(outcome string) {
		once.Do(func() {
			span.DurationMS = time.Since(started).Seconds() * 1000
			span.Status = outcome
			if span.Validate() == nil {
				d.record(span)
			}
		})
	}
}
