package workflows

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"otto/internal/telemetry"
)

type workflowObservedSink struct {
	mu    sync.Mutex
	epoch int
	spans []telemetry.SpanRecord
}

func (*workflowObservedSink) Enabled() bool { return true }

func (s *workflowObservedSink) Record(span telemetry.SpanRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.spans = append(s.spans, span)
}

func (s *workflowObservedSink) RecordDuringConsent() func(telemetry.SpanRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	epoch := s.epoch
	return func(span telemetry.SpanRecord) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.epoch == epoch {
			s.spans = append(s.spans, span)
		}
	}
}

func (s *workflowObservedSink) revokeThenEnable() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.epoch++
}

func (s *workflowObservedSink) capture() (*telemetry.DeferredSpan, telemetry.SpanRecord) {
	parent := telemetry.NewSpanRecord("http.post.workflows..id..run", "workflows", 0)
	return telemetry.CaptureDeferredSpan(telemetry.Scope(context.Background(), s, parent), "workflows.run"), parent
}

func TestWorkflowRunObservationQueuedRevocationAndRecoveryKeepDurableOwnership(t *testing.T) {
	s, store, sub, _ := workflowService(t)
	ctx := context.Background()
	sink := &workflowObservedSink{}
	create := func(name string, n Node) Workflow {
		t.Helper()
		wf, e := store.Create(ctx, "w", name, "", "", Graph{Nodes: []Node{n}}, "u")
		if e != nil {
			t.Fatal(e)
		}
		return wf
	}
	start := func(wf Workflow, span *telemetry.DeferredSpan) WorkflowRun {
		t.Helper()
		r, e := s.Start(ctx, StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", Observation: span})
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	settle := func(r WorkflowRun, want RunStatus) {
		t.Helper()
		final := awaitWorkflow(t, store, r.ID)
		awaitOwnedExit(t, s, r.ID)
		if final.Status != want {
			t.Fatalf("run state = %s, want %s", final.Status, want)
		}
	}
	block := create("private occupied permit", Node{ID: "bad", Kind: "condition", Params: json.RawMessage(`{"expr":"1 / 0"}`), Retry: &RetryPolicy{MaxAttempts: 1, BackoffMS: 60000, Factor: 1}})
	pass := create("private successful work", Node{ID: "log", Kind: "log"})
	fail := create("private failed work", Node{ID: "fail", Kind: "condition", Params: json.RawMessage(`{"expr":"1 / 0"}`)})

	busy := start(block, nil)
	waitAttemptEvent(t, sub, busy.ID)
	old, _ := sink.capture()
	revoked := start(pass, old)
	if s.RuntimeCounts().Queued != 1 {
		t.Fatal("positive control did not queue behind the active permit")
	}
	sink.revokeThenEnable()
	cancelTrace, _ := sink.capture()
	canceled := start(pass, cancelTrace)
	if _, e := s.Cancel(ctx, canceled.ID); e != nil {
		t.Fatal(e)
	}
	if _, e := s.RetryNode(ctx, RetryRequest{RunID: canceled.ID, NodeID: "log"}); e != nil {
		t.Fatal(e)
	}
	if _, e := s.Cancel(ctx, busy.ID); e != nil {
		t.Fatal(e)
	}
	awaitOwnedExit(t, s, busy.ID)
	settle(revoked, RunSuccess)
	settle(canceled, RunSuccess)
	if len(sink.spans) != 0 {
		t.Fatal("revoked admission or canceled queue/retry emitted old observation")
	}

	ok, okParent := sink.capture()
	errSpan, errParent := sink.capture()
	settle(start(pass, ok), RunSuccess)
	settle(start(fail, errSpan), RunError)
	if len(sink.spans) != 2 {
		t.Fatalf("terminal retained spans = %d, want 2", len(sink.spans))
	}
	for i, want := range []struct {
		parent telemetry.SpanRecord
		status string
	}{{okParent, "ok"}, {errParent, "error"}} {
		got := sink.spans[i]
		if got.TraceID != want.parent.TraceID || got.ParentSpanID == nil || *got.ParentSpanID != want.parent.SpanID ||
			got.Name != "workflows.run" || got.Component != "workflows" || got.Kind != "internal" || got.Status != want.status ||
			len(got.Attributes) != 0 || got.Validate() != nil {
			t.Fatalf("unexpected retained span at terminal state: %+v", got)
		}
	}

	busy = start(block, nil)
	waitAttemptEvent(t, sub, busy.ID)
	recovery, _ := sink.capture()
	saved := start(pass, recovery)
	s.Close()
	if row, e := store.GetRun(ctx, saved.ID); e != nil || row.Status != RunPending {
		t.Fatalf("shutdown modified the committed pending run: %s, %v", row.Status, e)
	}
	var e error
	s, e = NewService(s.o)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(s.Close)
	if e = s.ResumeQueued(ctx); e != nil {
		t.Fatal(e)
	}
	settle(saved, RunSuccess)
	if len(sink.spans) != 2 {
		t.Fatal("recovering persisted queue rebuilt an old request observation")
	}
}
