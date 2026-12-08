package app

import (
	"context"
	"otto/internal/desktop/ownedchild"
	"testing"
)

func TestSelectedNormalCloseDoesNotReturnOwnParentCancellation(t *testing.T) {
	request, original, start, _ := selectedChildFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	child := newSelectedChildOwner(ctx, request, start, func(context.Context, ownedchild.Ready) error { return nil })
	if err := child.Start(ctx); err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{})
	close(closed)
	runtime := &selectedOwnedRuntime{ctx: ctx, cancel: cancel, child: child, started: true, startupDone: closed, watchDone: closed}
	if err := runtime.Close(context.Background()); err != nil {
		t.Fatal("normal close returned the parent cancellation it deliberately issued", err)
	}
	if !runtime.ShutdownComplete() || original.waitCalls.Load() != 1 {
		t.Fatal("normal close did not join original child exactly once")
	}
}
