package product

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestStudioStartAdmissionOwnsWorkerBeforeReturningAndRetainsTimeout(t *testing.T) {
	owner := newStudioTasks()
	started, release := make(chan struct{}), make(chan struct{})
	done, e := startStudio(owner, func(ctx context.Context) (int, error) { close(started); <-ctx.Done(); <-release; return 7, nil })
	if e != nil {
		t.Fatal(e)
	}
	<-started
	cap, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if e = owner.Close(cap); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(e)
	}
	if _, e = startStudio(owner, func(context.Context) (int, error) { t.Error("accepted after close"); return 0, nil }); e == nil {
		t.Fatal("closed owner admitted retry")
	}
	close(release)
	result := <-done
	if result.value != 7 || result.err != nil {
		t.Fatal(result)
	}
	if e = owner.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
}
