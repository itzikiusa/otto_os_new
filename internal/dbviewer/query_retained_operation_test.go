package dbviewer

import (
	"context"
	"errors"
	"otto/internal/dbdrivers/model"
	"sync"
	"testing"
	"time"
)

type retainedQueryWorker struct {
	*resolutionDriver
	entered, canceled, release, returned chan struct{}
}

func (d *retainedQueryWorker) RunTracked(ctx context.Context, _ model.Config, _ model.QueryRequest, _ *model.CancelToken) (model.QueryResult, error) {
	close(d.entered)
	<-ctx.Done()
	close(d.canceled)
	<-d.release
	defer close(d.returned)
	return model.QueryResult{}, ctx.Err()
}

func TestRequestCancellationKeepsServiceCloseWaitingForNativeWorker(t *testing.T) {
	s, _, c, base := resolutionFixture(t)
	driver := &retainedQueryWorker{resolutionDriver: base, entered: make(chan struct{}), canceled: make(chan struct{}), release: make(chan struct{}), returned: make(chan struct{})}
	s.registry.drivers[model.Redis] = driver
	var once sync.Once
	unblock := func() { once.Do(func() { close(driver.release) }) }
	t.Cleanup(func() { unblock(); _ = s.Close(context.Background()) })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	requestDone := make(chan error, 1)
	go func() {
		_, err := s.Run(ctx, c.ID, "alice", model.QueryRequest{Statement: "GET fixture"})
		requestDone <- err
	}()
	select {
	case <-driver.entered:
	case <-time.After(time.Second):
		t.Fatal("fake native worker never entered")
	}
	cancel()
	select {
	case <-driver.canceled:
	case <-time.After(time.Second):
		t.Fatal("request cancellation did not reach native worker")
	}
	select {
	case err := <-requestDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatal("request cancellation error changed", err)
		}
	case <-time.After(time.Second):
		t.Fatal("request remained blocked on detached native worker")
	}
	s.operations.mu.Lock()
	pending := s.operations.count
	s.operations.mu.Unlock()
	if pending != 1 {
		t.Fatal("canceled request lost its still-running native operation lease", pending)
	}
	waiter, stop := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer stop()
	if err := s.Close(waiter); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("Service.Close reported success while native worker retained its resources", err)
	}
	select {
	case <-driver.returned:
		t.Fatal("test released native worker too early")
	default:
	}
	select {
	case <-s.shutdownDone:
		t.Fatal("shutdown ownership ended before native worker")
	default:
	}
	unblock()
	if err := s.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-driver.returned:
	default:
		t.Fatal("Close returned before native worker completed")
	}
}
