package dbviewer

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/core"
)

func TestConnectionCloseSynchronousRetirementCoalescesAndSurvivesObserverCancel(t *testing.T) {
	states := newConnectionLifecycles(time.Second)
	old := mustValue(states.admit("c"))
	gate := make(chan struct{})
	entered := make(chan struct{})
	var captures atomic.Int32
	var releases atomic.Int32
	capture := func() closeBundle {
		captures.Add(1)
		return closeBundle{cancel: []func(context.Context){func(ctx context.Context) {
			close(entered)
			select {
			case <-gate:
			case <-ctx.Done():
			}
		}}, release: []func(){func() { releases.Add(1) }}}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- states.close(ctx, "c", capture) }()
	<-entered
	assertErrorKind(t, old.Check(), core.Conflict, "Connection closed")
	_, e := states.admit("c")
	assertErrorKind(t, e, core.Conflict, "Connection closed")
	canceledObserver := make(chan error, 1)
	go func() { canceledObserver <- states.close(ctx, "c", capture) }()
	cancel()
	if e := <-done; e != context.Canceled {
		t.Fatal(e)
	}
	if e := <-canceledObserver; e != context.Canceled {
		t.Fatal(e)
	}
	if captures.Load() != 1 {
		t.Fatalf("concurrent close recaptured replacement: %d", captures.Load())
	}
	close(gate)
	mustOK(t, states.wait(context.Background(), "c"))
	fresh := mustValue(states.admit("c"))
	if fresh == old || releases.Load() != 1 {
		t.Fatal("old token reused or cleanup incomplete")
	}
	mustOK(t, fresh.Check())
}
func TestConnectionClosePhaseOrderBoundsAndCapturedGeneration(t *testing.T) {
	states := newConnectionLifecycles(20 * time.Millisecond)
	old := mustValue(states.admit("c"))
	var mu sync.Mutex
	events := []string{}
	add := func(s string) { mu.Lock(); events = append(events, s); mu.Unlock() }
	stop := make(chan struct{})
	cancelEntered := make(chan struct{})
	var capturedClose atomic.Int32
	capture := func() closeBundle {
		return closeBundle{cancel: []func(context.Context){func(ctx context.Context) { add("cancel"); close(cancelEntered); <-ctx.Done(); <-stop }}, close: []func(context.Context){func(context.Context) { capturedClose.Add(1); add("close") }}, release: []func(){func() { add("release") }}}
	}
	done := make(chan error, 1)
	go func() { done <- states.close(context.Background(), "c", capture) }()
	<-cancelEntered
	select {
	case e := <-done:
		mustOK(t, e)
	case <-time.After(time.Second):
		t.Fatal("close phase timeout not bounded")
	}
	fresh := mustValue(states.admit("c"))
	mustOK(t, fresh.Check())
	assertErrorKind(t, old.Check(), core.Conflict, "Connection closed")
	if capturedClose.Load() != 1 {
		t.Fatal("captured old driver not closed")
	}
	mu.Lock()
	actual := append([]string{}, events...)
	mu.Unlock()
	if len(actual) != 3 || actual[0] != "cancel" || actual[1] != "close" || actual[2] != "release" {
		t.Fatal(actual)
	}
	close(stop)
	// Finishing a timed-out old callback cannot retire or close the replacement.
	mustOK(t, fresh.Check())
}
func TestConnectionCloseUnrelatedAdmissionAndEmptyClose(t *testing.T) {
	states := newConnectionLifecycles(time.Second)
	gate := make(chan struct{})
	entered := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- states.close(context.Background(), "c", func() closeBundle {
			return closeBundle{close: []func(context.Context){func(context.Context) { close(entered); <-gate }}}
		})
	}()
	<-entered
	mustOK(t, mustValue(states.admit("other")).Check())
	mustOK(t, states.close(context.Background(), "empty", func() closeBundle { return closeBundle{} }))
	mustOK(t, mustValue(states.admit("empty")).Check())
	close(gate)
	mustOK(t, <-done)
}

func TestConnectionCloseCapturesBeforeRetirementAndDetachesAfter(t *testing.T) {
	states := newConnectionLifecycles(time.Second)
	old := mustValue(states.admit("c"))
	prepared, captured := false, false
	mustOK(t, states.closePrepared(context.Background(), "c", func() func() closeBundle {
		mustOK(t, old.Check())
		prepared = true
		return func() closeBundle {
			assertErrorKind(t, old.Check(), core.Conflict, "Connection closed")
			captured = true
			return closeBundle{}
		}
	}))
	if !prepared || !captured {
		t.Fatal("close admission ordering was not executed")
	}
}
