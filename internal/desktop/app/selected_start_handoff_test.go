package app

import (
	"context"
	"errors"
	"otto/internal/desktop/ownedchild"
	"testing"
	"time"
)

func TestSelectedChildCancellationJoinsOriginalStartBeforeFileRelease(t *testing.T) {
	request, _, _, _ := selectedChildFixture(t)
	entered, release := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner := newSelectedChildOwner(context.Background(), request, func(ctx context.Context) (ownedchild.Child, error) { close(entered); <-release; return nil, ctx.Err() }, func(context.Context, ownedchild.Ready) error {
		t.Error("failed original Start reached admission")
		return nil
	})
	result := make(chan error, 1)
	go func() { result <- owner.Start(ctx) }()
	<-entered
	cancel()
	early := false
	select {
	case <-result:
		early = true
	case <-time.After(15 * time.Millisecond):
	}
	if owner.ShutdownComplete() {
		t.Error("blocked original Start reported joined")
	}
	close(release)
	if early {
		_ = owner.Close(context.Background())
		t.Fatal("cancellation returned and allowed caller to close ExtraFiles while original Start still owned handoff")
	}
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled original Start did not settle after actual release")
	}
	_ = owner.Close(context.Background())
	if !owner.ShutdownComplete() {
		t.Fatal("original Start/Run did not join")
	}
}
