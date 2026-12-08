package telemetry

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
)

type collectSink struct {
	mu      sync.Mutex
	spans   []SpanRecord
	enabled atomic.Bool
}

func newCollect(enabled bool) *collectSink { s := &collectSink{}; s.enabled.Store(enabled); return s }
func (s *collectSink) Enabled() bool       { return s.enabled.Load() }
func (s *collectSink) Record(span SpanRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.spans = append(s.spans, span)
}
func (s *collectSink) records() []SpanRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]SpanRecord{}, s.spans...)
}

// crates/otto-telemetry/src/context.rs: source3 tests /9 original assertions.
func TestSourceScopedPhasesReachTheSinkAsChildren(t *testing.T) {
	sink := newCollect(true)
	parent := NewSpanRecord("request", "server", 0)
	want := errors.New("boom")
	_, out := MeasureResult(Scope(context.Background(), sink, parent), "phase", func(context.Context) (struct{}, error) { return struct{}{}, want })
	if out != want {
		t.Fatal(out)
	}
	spans := sink.records()
	if len(spans) != 1 {
		t.Fatal(spans)
	}
	if spans[0].Name != "phase" {
		t.Fatal(spans)
	}
	if spans[0].Status != "error" {
		t.Fatal(spans)
	}
	if spans[0].TraceID != parent.TraceID {
		t.Fatal(spans)
	}
	if spans[0].ParentSpanID == nil || *spans[0].ParentSpanID != parent.SpanID {
		t.Fatal(spans)
	}
}
func TestSourceADisabledSinkRecordsNothing(t *testing.T) {
	sink := newCollect(false)
	parent := NewSpanRecord("request", "server", 0)
	Measure(Scope(context.Background(), sink, parent), "phase", func(context.Context) struct{} { return struct{}{} })
	if len(sink.records()) != 0 {
		t.Fatal(sink.records())
	}
}
func TestSourceUninstrumentedWorkKeepsValueAndError(t *testing.T) {
	if out := Measure(context.Background(), "phase", func(context.Context) int { return 7 }); out != 7 {
		t.Fatal(out)
	}
	want := errors.New("same error")
	_, got := MeasureResult(context.Background(), "phase", func(context.Context) (struct{}, error) { return struct{}{}, want })
	if got != want {
		t.Fatal(got)
	}
}
func TestNestedExplicitScopesPreserveTreeAndOpaqueStatus(t *testing.T) {
	sink := newCollect(true)
	parent := NewSpanRecord("request", "database", 0)
	ctx := Scope(context.Background(), sink, parent)
	want := errors.New("opaque error body must never be captured")
	got := Measure(ctx, "outer", func(inner context.Context) error {
		return Measure(inner, "inner", func(context.Context) error { return want })
	})
	if got != want {
		t.Fatal(got)
	}
	spans := sink.records()
	if len(spans) != 2 {
		t.Fatal(spans)
	}
	inner, outer := spans[0], spans[1]
	if inner.Name != "inner" || outer.Name != "outer" || inner.Status != "unset" || outer.Status != "unset" {
		t.Fatal(spans)
	}
	if inner.ParentSpanID == nil || *inner.ParentSpanID != outer.SpanID || outer.ParentSpanID == nil || *outer.ParentSpanID != parent.SpanID {
		t.Fatal(spans)
	}
	for _, span := range spans {
		if span.TraceID != parent.TraceID || span.Component != "database" || span.Kind != "internal" || len(span.Attributes) != 0 || span.DurationMS < 0 {
			t.Fatal(span)
		}
	}
	if inner.SpanID == outer.SpanID || outer.SpanID == parent.SpanID {
		t.Fatal("span identities reused")
	}
	if len(sink.records()) != 2 {
		t.Fatal("scope itself recorded its supplied parent")
	}
}
func TestPanickingWorkDoesNotRecord(t *testing.T) {
	for _, resultAware := range []bool{false, true} {
		t.Run(map[bool]string{false: "opaque", true: "result"}[resultAware], func(t *testing.T) {
			sink := newCollect(true)
			ctx := Scope(context.Background(), sink, NewSpanRecord("request", "server", 0))
			func() {
				defer func() {
					if r := recover(); r != "owned panic" {
						t.Fatal(r)
					}
				}()
				if resultAware {
					MeasureResult(ctx, "phase", func(context.Context) (int, error) { panic("owned panic") })
				} else {
					Measure(ctx, "phase", func(context.Context) int { panic("owned panic") })
				}
			}()
			if len(sink.records()) != 0 {
				t.Fatal("panic recorded as a finished phase", sink.records())
			}
		})
	}
}

// A cancelled token does not drop the source future. Normal await completion
// records even when cancellation is observable before or during the work.
func TestNormallyReturnedCancelledWorkStillRecords(t *testing.T) {
	for _, cancelBefore := range []bool{false, true} {
		for _, resultAware := range []bool{false, true} {
			t.Run(map[bool]string{false: "during", true: "before"}[cancelBefore]+"/"+map[bool]string{false: "opaque", true: "result"}[resultAware], func(t *testing.T) {
				sink := newCollect(true)
				parent := NewSpanRecord("request", "server", 0)
				ctx, cancel := context.WithCancel(Scope(context.Background(), sink, parent))
				defer cancel()
				if cancelBefore {
					cancel()
				}
				if resultAware {
					value, err := MeasureResult(ctx, "phase", func(work context.Context) (int, error) { cancel(); return 7, work.Err() })
					if value != 7 || err != context.Canceled {
						t.Fatal(value, err)
					}
				} else {
					value := Measure(ctx, "phase", func(context.Context) int { cancel(); return 7 })
					if value != 7 {
						t.Fatal(value)
					}
				}
				spans := sink.records()
				if len(spans) != 1 {
					t.Fatal("normally returned work must record", spans)
				}
				want := "unset"
				if resultAware {
					want = "error"
				}
				if spans[0].Status != want || spans[0].Name != "phase" || spans[0].TraceID != parent.TraceID || spans[0].ParentSpanID == nil || *spans[0].ParentSpanID != parent.SpanID {
					t.Fatal(spans)
				}
				if len(spans[0].Attributes) != 0 {
					t.Fatal("error content captured", spans)
				}
			})
		}
	}
}
func TestScopesAreCallerOwnedAndDoNotLeakAcrossGoroutines(t *testing.T) {
	sink := newCollect(true)
	parentA, parentB := NewSpanRecord("request", "git", 0), NewSpanRecord("request", "database", 0)
	var wg sync.WaitGroup
	for _, p := range []SpanRecord{parentA, parentB} {
		wg.Add(1)
		go func(p SpanRecord) {
			defer wg.Done()
			Measure(Scope(context.Background(), sink, p), "phase", func(context.Context) int { return 1 })
		}(p)
	}
	wg.Wait()
	for _, s := range sink.records() {
		switch s.TraceID {
		case parentA.TraceID:
			if s.Component != "git" || s.ParentSpanID == nil || *s.ParentSpanID != parentA.SpanID {
				t.Fatal(s)
			}
		case parentB.TraceID:
			if s.Component != "database" || s.ParentSpanID == nil || *s.ParentSpanID != parentB.SpanID {
				t.Fatal(s)
			}
		default:
			t.Fatal(s)
		}
	}
	if len(sink.records()) != 2 {
		t.Fatal(sink.records())
	}
	Measure(context.Background(), "outside", func(context.Context) int { return 1 })
	if len(sink.records()) != 2 {
		t.Fatal("global context leaked")
	}
}
