package telemetrycollector

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"otto/internal/telemetry"
)

func TestDeferredWorkflowRunSpanCannotOutliveAdmissionConsent(t *testing.T) {
	ctx := context.Background()
	s := coreService(t)
	off := s.Config()
	on := off
	on.Enabled = true
	parent := telemetry.NewSpanRecord("http.post.workflows..id..run", "workflows", 0)
	parent.Attributes["ignored-private-fixture"] = "private-parent-metadata"
	scope := telemetry.Scope(ctx, s, parent)
	if launch := telemetry.CaptureDeferredSpan(scope, "workflows.run"); launch != nil {
		t.Fatal("disabled consent captured a delayed operation")
	}
	configure := func(cfg telemetry.Config) {
		t.Helper()
		if e := s.Configure(ctx, cfg); e != nil {
			t.Fatal(e)
		}
	}
	configure(on)
	queuedBeforeRevoke := telemetry.CaptureDeferredSpan(scope, "workflows.run")
	runningBeforeRevoke := telemetry.CaptureDeferredSpan(scope, "workflows.run").Start()
	if queuedBeforeRevoke == nil || runningBeforeRevoke == nil {
		t.Fatal("enabled consent did not capture the selected scope")
	}
	configure(off)
	configure(on)
	queuedBeforeRevoke.Start()("error")
	runningBeforeRevoke("error")
	if n := s.Status().Queued; n != 0 {
		t.Fatalf("stale admission queued %d terminal observations", n)
	}
	current := telemetry.CaptureDeferredSpan(scope, "workflows.run").Start()
	if current == nil {
		t.Fatal("new consent did not capture the new action")
	}
	current("error")
	current("ok")
	s.mu.Lock()
	if len(s.queue) != 1 {
		n := len(s.queue)
		s.mu.Unlock()
		t.Fatalf("current terminal observation queued %d records", n)
	}
	child := s.queue[0].span
	s.mu.Unlock()
	if child.TraceID != parent.TraceID || child.ParentSpanID == nil || *child.ParentSpanID != parent.SpanID ||
		child.Status != "error" || len(child.Attributes) != 0 {
		t.Fatal("terminal observation lost static scope or adopted parent data")
	}
	encoded, e := json.Marshal(otlpErrors([]telemetry.SpanRecord{child}))
	if e != nil || strings.Contains(string(encoded), "private-parent-metadata") ||
		!strings.Contains(string(encoded), "operation.error") || !strings.Contains(string(encoded), child.SpanID) {
		t.Fatal("fixed correlated error projection retained unexpected data")
	}
}
