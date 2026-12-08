package product

import (
	"context"
	"testing"
)

func TestBlenderCompletedCloseDoesNotInvokeExecutorTwice(t *testing.T) {
	executor := &retryBlenderExecutor{}
	service, _, _, _ := blenderFixture(t, &executor.blenderMock)
	service.options.Executor = executor
	if err := service.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := service.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	executor.mu.Lock()
	calls := executor.closes
	executor.mu.Unlock()
	if calls != 1 {
		t.Fatal("proved close reran native executor cleanup", calls)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := service.Close(canceled); err != nil {
		t.Fatal("proved close lost idempotence for an expired waiter", err)
	}
}
