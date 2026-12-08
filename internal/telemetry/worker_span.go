package telemetry

import (
	"context"
	"sync"
	"time"
)

// BeginWorkerSpan scopes an admitted private worker call and accepts only its
// measured duration and fixed outcome. The request context stays in the host.
func BeginWorkerSpan(ctx context.Context, name string) (string, func(uint64, string)) {
	if ctx.Err() != nil {
		return "", nil
	}
	f, span, ok := child(ctx, name)
	if !ok || !ValidID(f.traceID, 32) || !ValidID(f.spanID, 16) || !SafeName(name) || !SafeName(f.component) {
		return "", nil
	}
	var record func(SpanRecord)
	switch sink := f.sink.(type) {
	case interface{ RecordDeferredDuringConsent() func(SpanRecord) }:
		record = sink.RecordDeferredDuringConsent()
	case interface{ RecordDuringConsent() func(SpanRecord) }:
		record = sink.RecordDuringConsent()
	}
	if record == nil {
		return "", nil
	}
	span.Kind = "client"
	var once sync.Once
	return "00-" + span.TraceID + "-" + span.SpanID + "-01", func(duration uint64, outcome string) {
		if duration == 0 || duration > uint64(time.Hour) || (outcome != "ok" && outcome != "error") {
			return
		}
		once.Do(func() {
			span.StartUnixNano = subSat(NowNanos(), duration)
			span.DurationMS = float64(duration) / 1e6
			span.Status = outcome
			record(span)
		})
	}
}
