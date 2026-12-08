package control

import (
	"context"
	"errors"
	"otto/internal/core"
	"sync"
	"testing"
)

func TestOperationGatesSerializeAndReleaseCanceledWaiters(t *testing.T) {
	s := New()
	release, e := s.Operation(context.Background(), "s")
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e = s.Operation(ctx, "s"); e != context.Canceled {
		t.Fatalf("canceled waiter: %v", e)
	}
	other, e := s.Operation(context.Background(), "other")
	if e != nil {
		t.Fatal(e)
	}
	other()
	var wg sync.WaitGroup
	wg.Add(1)
	entered := make(chan struct{})
	go func() {
		defer wg.Done()
		r, e := s.Operation(context.Background(), "s")
		if e != nil {
			t.Error(e)
			return
		}
		close(entered)
		r()
	}()
	select {
	case <-entered:
		t.Fatal("overlapping operations")
	default:
	}
	release()
	release()
	wg.Wait()
	if n := s.OperationKeys(); n != 0 {
		t.Fatalf("retained %d idle keys", n)
	}
}
func TestMetaAdmissionRetainsStopHandleAndGeneration(t *testing.T) {
	s := New()
	old, e := s.AdmitMeta("s", "plan")
	if e != nil {
		t.Fatal(e)
	}
	_, e = s.AdmitMeta("s", "plan")
	var conflict *core.Error
	if !errors.As(e, &conflict) || conflict.Kind != core.Conflict || conflict.Detail != "plan is already running for this swarm" {
		t.Fatalf("duplicate: %v", e)
	}
	recruit, e := s.AdmitMeta("s", "recruit")
	if e != nil {
		t.Fatal(e)
	}
	defer recruit.Close()
	old.Cancel.Track("a")
	old.Cancel.Track("a")
	kind := "plan"
	handles := s.SignalMeta("s", &kind)
	if len(handles) != 1 || handles[0] != old.Cancel || !old.Cancel.Cancelled() || recruit.Cancel.Cancelled() {
		t.Fatal("stop crossed meta kind")
	}
	ids := old.Cancel.Sessions()
	if len(ids) != 2 {
		t.Fatal(ids)
	}
	ids[0] = "changed"
	if old.Cancel.Sessions()[0] != "a" {
		t.Fatal("session ownership leaked")
	}
	s.EndMeta("s", "plan")
	next, e := s.AdmitMeta("s", "plan")
	if e != nil {
		t.Fatal(e)
	}
	old.Close()
	if _, e = s.AdmitMeta("s", "plan"); e == nil {
		t.Fatal("old guard erased replacement")
	}
	next.Close()
	if got := s.SignalMeta("s", nil); len(got) != 1 {
		t.Fatal("Stop must retain admitted recruit handle")
	}
}
func TestVerifierInvalidationRetainsDevBranchUntilDrain(t *testing.T) {
	s := New()
	old, ok := s.AdmitVerification("task", "dev", "s")
	if !ok {
		t.Fatal("admission")
	}
	if _, ok = s.AdmitVerification("task", "other", "s"); ok {
		t.Fatal("double controller")
	}
	s.InvalidateTask("task")
	if !old.Cancel.Cancelled() || !s.IsVerifying("task") || !s.AgentUnderVerification("dev") {
		t.Fatal("invalidation released branch before drain")
	}
	taken := s.TakeVerification("task")
	if taken != old.Cancel {
		t.Fatal("lost cancellation generation")
	}
	replacement, ok := s.AdmitVerification("task", "next", "s")
	if !ok {
		t.Fatal("replacement")
	}
	old.Close()
	if !s.AgentUnderVerification("next") {
		t.Fatal("old guard erased replacement")
	}
	sibling, ok := s.AdmitVerification("other", "otherdev", "other-swarm")
	if !ok {
		t.Fatal("sibling")
	}
	defer sibling.Close()
	handles := s.TakeSwarmVerifications("s")
	if len(handles) != 1 || handles[0] != replacement.Cancel || !replacement.Cancel.Cancelled() {
		t.Fatal("swarm stop")
	}
	if !s.IsVerifying("other") {
		t.Fatal("cross-swarm removal")
	}
	replacement.Close()
}
