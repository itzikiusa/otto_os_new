package runtime

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestHostCloseFencesCancelsAndTruthfullyWaitsAcceptedWork(t *testing.T) {
	options, store := hostFixture(t)
	h, e := NewHost(context.Background(), options)
	if e != nil {
		t.Fatal(e)
	}
	doneRelease := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(doneRelease) }); h.Close() })
	operation, release, e := h.admitOperation(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	done := make(chan struct{})
	go func() { defer close(done); defer release(); <-operation.Done(); <-doneRelease }()
	// Use a private real admission held after observing cancellation, modelling
	// a manager operation whose actual cleanup must finish before borrowed state.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if e = h.CloseContext(ctx); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal("false joined close", e)
	}
	if _, _, e = h.admitOperation(context.Background()); e == nil {
		t.Fatal("late admission")
	}
	if _, e = store.Reader.ExecContext(context.Background(), "SELECT 1"); e != nil {
		t.Fatal("borrowed state closed", e)
	}
	once.Do(func() { close(doneRelease) })
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("accepted work orphaned")
	}
	if e = h.CloseContext(context.Background()); e != nil {
		t.Fatal(e)
	}
}
