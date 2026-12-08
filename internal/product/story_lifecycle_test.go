package product

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestSourceDeletionCancelsThenDrainsAndBlocksLateAdmission(t *testing.T) {
	ctx := context.Background()
	id := t.Name()
	turn, err := ClaimStoryTurn(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	signal := StoryCancellation(id)
	deleting := make(chan *StoryDeletion, 1)
	go func() {
		g, e := BeginStoryDelete(ctx, id)
		if e != nil {
			panic(e)
		}
		deleting <- g
	}()
	select {
	case <-signal:
	case <-time.After(time.Second):
		t.Fatal("delete did not cancel")
	}
	select {
	case <-deleting:
		t.Fatal("must wait for final publication")
	default:
	}
	turn.Close()
	deletion := <-deleting
	late := make(chan error, 1)
	go func() {
		g, e := ClaimStoryTurn(ctx, id)
		if g != nil {
			g.Close()
		}
		late <- e
	}()
	// Observe admission's retained state before dropping the deletion owner.
	waitStoryRefs(t, id, 2)
	select {
	case <-late:
		t.Fatal("late admission crossed deletion guard")
	case <-time.After(5 * time.Millisecond):
	}
	deletion.Close()
	if err := <-late; err == nil {
		t.Fatal("canceled startup admitted")
	}
	fresh, e := ClaimStoryTurn(ctx, id+"other")
	if e != nil {
		t.Fatal(e)
	}
	fresh.Close()
}
func TestSourceCancelledStartupCannotProceedAsANewTurn(t *testing.T) {
	ctx := context.Background()
	id := t.Name()
	turn, e := ClaimStoryTurn(ctx, id)
	if e != nil {
		t.Fatal(e)
	}
	signal := StoryCancellation(id)
	done := make(chan struct{})
	go func() {
		g, e := BeginStoryDelete(ctx, id)
		if e != nil {
			panic(e)
		}
		g.Close()
		close(done)
	}()
	select {
	case <-signal:
	case <-time.After(time.Second):
		t.Fatal("missing cancellation")
	}
	select {
	case <-signal:
	default:
		t.Fatal("signal not canceled")
	}
	turn.Close()
	<-done
}
func TestStoryLifecycleCanceledWaitersAndWeakSignalLifetime(t *testing.T) {
	ctx := context.Background()
	id := t.Name()
	turn, e := ClaimStoryTurn(ctx, id)
	if e != nil {
		t.Fatal(e)
	}
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if g, e := BeginStoryDelete(cancelCtx, id); !errors.Is(e, context.Canceled) || g != nil {
		t.Fatalf("canceled delete: %v %v", g, e)
	}
	if g, e := ClaimStoryTurn(ctx, id); e == nil || g != nil {
		t.Fatal("canceled deletion must fence current owner")
	}
	turn.Close()
	turn.Close()
	// A cancel signal alone does not retain the source's weak Story state.
	old := StoryCancellation(id)
	g, e := ClaimStoryTurn(ctx, id)
	if e != nil {
		t.Fatal(e)
	}
	deletion, e := beginStoryDeleteForTest(ctx, id, g)
	if e != nil {
		t.Fatal(e)
	}
	deletion.Close()
	select {
	case <-old:
		t.Fatal("signal-only state retained")
	default:
	}
}
func beginStoryDeleteForTest(ctx context.Context, id string, g *StoryTurn) (*StoryDeletion, error) {
	done := make(chan *StoryDeletion, 1)
	errc := make(chan error, 1)
	go func() { d, e := BeginStoryDelete(ctx, id); done <- d; errc <- e }()
	select {
	case <-StoryCancellation(id):
	case <-time.After(time.Second):
		return nil, errors.New("missing cancel")
	}
	g.Close()
	return <-done, <-errc
}
func waitStoryRefs(t *testing.T, id string, want int) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		storyRegistry.Lock()
		s := storyRegistry.states[id]
		n := 0
		if s != nil {
			n = s.refs
		}
		storyRegistry.Unlock()
		if n >= want {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("admission never entered registry")
}
