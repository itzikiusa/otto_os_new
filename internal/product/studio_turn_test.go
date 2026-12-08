package product

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestSourceDuplicateTurnsAreRejectedUntilOwnerFinishes(t *testing.T) {
	id := t.Name()
	a, e := claimStudioTurn("discovery", "ws", id, nil)
	if e != nil {
		t.Fatal(e)
	}
	if b, e := claimStudioTurn("discovery", "ws", id, nil); e == nil || b != nil {
		t.Fatal("duplicate admitted")
	}
	a.Close()
	b, e := claimStudioTurn("discovery", "ws", id, nil)
	if e != nil {
		t.Fatal(e)
	}
	b.Close()
}
func TestSourceIndependentWorkspacesAndConversationTypes(t *testing.T) {
	id := t.Name()
	a, _ := claimStudioTurn("discovery", "wa", id, nil)
	defer a.Close()
	b, e := claimStudioTurn("discovery", "wb", id, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer b.Close()
	c, e := claimStudioTurn("refinement", "wa", id, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	if d, e := claimStudioTurn("refinement", "wa", id, nil); e == nil || d != nil {
		t.Fatal("duplicate refinement admitted")
	}
}
func TestSourceCancelingATurnReleasesConversation(t *testing.T) {
	id := t.Name()
	ctx, cancel := context.WithCancel(context.Background())
	started, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		a, _ := claimStudioTurn("refinement", "ws", id, nil)
		defer a.Close()
		close(started)
		<-ctx.Done()
	}()
	<-started
	if a, e := claimStudioTurn("refinement", "ws", id, nil); e == nil || a != nil {
		t.Fatal("running owner not retained")
	}
	cancel()
	<-done
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatal("worker not canceled")
	}
	a, e := claimStudioTurn("refinement", "ws", id, nil)
	if e != nil {
		t.Fatal(e)
	}
	a.Close()
}
func TestSourceStopTargetsExactTurnAndWaitsForCleanup(t *testing.T) {
	ctx := context.Background()
	id := t.Name()
	a, _ := claimStudioTurn("discovery", "ws", id, ptr("turn-a"))
	signal := a.Cancelled()
	if ok, e := stopStudioTurn(ctx, "discovery", "other-ws", id, "turn-a"); ok || e != nil {
		t.Fatal("wrong workspace matched")
	}
	if ok, e := stopStudioTurn(ctx, "discovery", "ws", id, "stale"); ok || e != nil {
		t.Fatal("wrong generation matched")
	}
	select {
	case <-signal:
		t.Fatal("stale Stop canceled owner")
	default:
	}
	done := make(chan bool, 1)
	go func() { ok, _ := stopStudioTurn(ctx, "discovery", "ws", id, "turn-a"); done <- ok }()
	<-signal
	select {
	case <-done:
		t.Fatal("Stop did not drain")
	default:
	}
	if b, e := claimStudioTurn("discovery", "ws", id, nil); e == nil || b != nil {
		t.Fatal("stopping owner lost admission")
	}
	a.Close()
	if !<-done {
		t.Fatal("matching Stop lost")
	}
	b, e := claimStudioTurn("discovery", "ws", id, ptr("turn-b"))
	if e != nil {
		t.Fatal(e)
	}
	defer b.Close()
	if ok, _ := stopStudioTurn(ctx, "discovery", "ws", id, "turn-a"); ok {
		t.Fatal("old Stop matched successor")
	}
	select {
	case <-b.Cancelled():
		t.Fatal("successor canceled")
	default:
	}
}
func TestSourceMalformedTurnIdentityBeforeAdmission(t *testing.T) {
	for _, id := range []string{"", strings.Repeat("x", 129), "a\x00b", strings.Repeat("é", 65)} {
		if a, e := claimStudioTurn("refinement", "ws", t.Name(), &id); e == nil || a != nil {
			t.Fatal("invalid id admitted")
		}
	}
	a, e := claimStudioTurn("refinement", "ws", t.Name(), nil)
	if e != nil {
		t.Fatal(e)
	}
	a.Close()
}
func TestSourceDisconnectedSendKeepsStopOwnershipUntilCleanup(t *testing.T) {
	owner := newStudioTasks()
	defer owner.Close(context.Background())
	ctx, cancel := context.WithCancel(context.Background())
	id := t.Name()
	started, cleanup := make(chan struct{}), make(chan struct{})
	returned := make(chan error, 1)
	go func() {
		_, e := completeStudio(ctx, owner, func(work context.Context) (int, error) {
			a, e := claimStudioTurn("discovery", "ws", id, ptr("request"))
			if e != nil {
				return 0, e
			}
			defer a.Close()
			close(started)
			<-a.Cancelled()
			<-cleanup
			return 7, nil
		})
		returned <- e
	}()
	<-started
	cancel()
	if !errors.Is(<-returned, context.Canceled) {
		t.Fatal("caller not canceled")
	}
	done := make(chan bool, 1)
	go func() { ok, _ := stopStudioTurn(context.Background(), "discovery", "ws", id, "request"); done <- ok }()
	select {
	case <-done:
		t.Fatal("disconnect released owner before cleanup")
	case <-time.After(10 * time.Millisecond):
	}
	if b, e := claimStudioTurn("discovery", "ws", id, nil); e == nil || b != nil {
		t.Fatal("disconnected accepted work lost admission")
	}
	close(cleanup)
	if !<-done {
		t.Fatal("matching Stop failed")
	}
	a, e := claimStudioTurn("discovery", "ws", id, nil)
	if e != nil {
		t.Fatal(e)
	}
	a.Close()
}
func TestStudioTasksCloseFencesAndRetainsBlockedOwner(t *testing.T) {
	owner := newStudioTasks()
	started, release := make(chan struct{}), make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		completeStudio(context.Background(), owner, func(ctx context.Context) (int, error) { close(started); <-ctx.Done(); <-release; return 0, ctx.Err() })
	}()
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer cancel()
	if !errors.Is(owner.Close(ctx), context.DeadlineExceeded) {
		t.Fatal("Close claimed joined while blocked")
	}
	if _, e := completeStudio(context.Background(), owner, func(context.Context) (int, error) { t.Error("late work ran"); return 0, nil }); e == nil {
		t.Fatal("work accepted after Close")
	}
	close(release)
	if e := owner.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	<-done
}
func TestStudioTasksPanicIsUpstreamAndStillJoins(t *testing.T) {
	o := newStudioTasks()
	_, e := completeStudio(context.Background(), o, func(context.Context) (int, error) { panic("private panic") })
	if e == nil || !strings.Contains(e.Error(), "product turn task failed:") {
		t.Fatalf("panic error: %v", e)
	}
	if e = o.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
}
