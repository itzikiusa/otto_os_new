package product

import (
	"context"
	"errors"
	"otto/internal/runcancel"
	"testing"
	"time"
)

func TestSourceStopInterruptsActiveWorkBeforePublication(t *testing.T) {
	id := t.Name()
	owner, e := claimAgentAttempt(id)
	if e != nil {
		t.Fatal(e)
	}
	reg := runcancel.New()
	killed := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() { defer close(done); defer owner.Close(); <-killed }()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	stopped, e := stopAgentAttempt(ctx, reg, id, func(context.Context) {
		select {
		case killed <- struct{}{}:
		default:
		}
	})
	if e != nil {
		t.Fatal(e)
	}
	defer stopped.Close()
	<-done
	if g, e := claimAgentAttempt(id); e == nil || g != nil {
		t.Fatal("Stop did not retain publication ownership")
	}
}
func TestSourceStopCancelsProviderRegisteredAfterStop(t *testing.T) {
	id := t.Name()
	owner, _ := claimAgentAttempt(id)
	reg := runcancel.New()
	done := make(chan agentDrainResult, 1)
	go func() {
		g, e := stopAgentAttempt(context.Background(), reg, id, func(context.Context) {})
		done <- agentDrainResult{g, e}
	}()
	select {
	case <-done:
		t.Fatal("Stop finished while owner held")
	case <-time.After(5 * time.Millisecond):
	}
	flag := reg.Register(id)
	defer flag.Close()
	select {
	case <-done:
		t.Fatal("Stop bypassed owner")
	case <-time.After(60 * time.Millisecond):
	}
	if !flag.IsCancelled() {
		t.Fatal("late registration not canceled")
	}
	owner.Close()
	result := <-done
	if result.err != nil {
		t.Fatal(result.err)
	}
	defer result.guard.Close()
	if g, e := claimAgentAttempt(id); e == nil || g != nil {
		t.Fatal("retry bypassed stopping owner")
	}
}
func TestSourceRetryStaysExclusiveThroughResultPublicationAndStop(t *testing.T) {
	id := t.Name()
	owner, _ := claimAgentAttempt(id)
	if g, e := claimAgentAttempt(id); e == nil || g != nil {
		t.Fatal("provider return released final writes")
	}
	done := make(chan agentDrainResult, 1)
	go func() { g, e := drainAgentAttempt(context.Background(), id); done <- agentDrainResult{g, e} }()
	select {
	case <-done:
		t.Fatal("Stop did not wait")
	case <-time.After(5 * time.Millisecond):
	}
	owner.Close()
	if g, e := claimAgentAttempt(id); e == nil || g != nil {
		t.Fatal("Retry jumped queued Stop")
	}
	result := <-done
	if result.err != nil {
		t.Fatal(result.err)
	}
	if g, e := claimAgentAttempt(id); e == nil || g != nil {
		t.Fatal("Retry bypassed Stop final writes")
	}
	result.guard.Close()
	g, e := claimAgentAttempt(id)
	if e != nil {
		t.Fatal(e)
	}
	g.Close()
}
func TestSourceAbortedOwnerReleasesAndOtherAgentsIndependent(t *testing.T) {
	id := t.Name()
	guard, _ := claimAgentAttempt(id)
	other, e := claimAgentAttempt(id + "other")
	if e != nil {
		t.Fatal(e)
	}
	defer other.Close()
	ctx, cancel := context.WithCancel(context.Background())
	ready, done := make(chan struct{}), make(chan struct{})
	go func() { defer close(done); defer guard.Close(); close(ready); <-ctx.Done() }()
	<-ready
	cancel()
	<-done
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatal("owner not canceled")
	}
	g, e := claimAgentAttempt(id)
	if e != nil {
		t.Fatal(e)
	}
	g.Close()
}
func TestStopAgentContextCancellationJoinsQueuedWaiter(t *testing.T) {
	id := t.Name()
	owner, _ := claimAgentAttempt(id)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer cancel()
	g, e := stopAgentAttempt(ctx, runcancel.New(), id, func(context.Context) { t.Error("premature kill") })
	if !errors.Is(e, context.DeadlineExceeded) || g != nil {
		t.Fatalf("stop result %v %v", g, e)
	}
	owner.Close()
	next, e := claimAgentAttempt(id)
	if e != nil {
		t.Fatal("canceled Stop left queued owner", e)
	}
	next.Close()
}
