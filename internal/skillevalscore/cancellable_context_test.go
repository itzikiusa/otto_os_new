package skillevalscore

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestCancellableContextForOwnedPublication(t *testing.T) {
	var flag atomic.Bool
	ctx, stop := CancellableContext(context.Background(), &flag)
	flag.Store(true)
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("flag not observed")
	}
	stop()
	stop()
	plain, release := CancellableContext(context.Background(), nil)
	if plain.Err() != nil {
		t.Fatal(plain.Err())
	}
	release()
	if plain.Err() == nil {
		t.Fatal("release did not cancel")
	}
}
