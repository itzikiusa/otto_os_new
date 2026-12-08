package sqlast

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The request context remains live. Its run-side Err check merely coordinates
// a DIFFERENT context's actual Close, forcing the valid dequeue→Close→Start
// ordering without sleeps, random select control or production test hooks.
type closeBetweenDequeueAndStartContext struct {
	context.Context
	once    sync.Once
	onCheck func()
}

func (c *closeBetweenDequeueAndStartContext) Err() error {
	c.once.Do(c.onCheck)
	return c.Context.Err()
}

func TestCloseAfterDequeueDoesNotStartQueuedWorker(t *testing.T) {
	var starts, killed, waited atomic.Int32
	client, err := NewClient(testOptions(fixtureStarter(&starts, &killed, &waited, false, false)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Error(err)
		}
	})
	closeReturned := make(chan error, 1)
	boundaryError := make(chan error, 1)
	requestContext := &closeBetweenDequeueAndStartContext{Context: context.Background()}
	requestContext.onCheck = func() {
		go func() { closeReturned <- client.Close() }()
		select {
		case <-client.ctx.Done():
		case <-time.After(time.Second):
			boundaryError <- errors.New("actual Close never cancelled client at dequeue/start boundary")
		}
	}
	// Only run processes this job. Calling call would check the request context
	// before enqueueing and would not exercise the dequeue/start boundary.
	job := clientJob{ctx: requestContext, request: map[string]any{"op": "parse", "dialect": Generic, "sql": "SELECT 1"}, reply: make(chan exchangeResult, 1)}
	select {
	case client.jobs <- job:
	case <-time.After(time.Second):
		t.Fatal("private test job could not enter bounded queue")
	}
	select {
	case err := <-closeReturned:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("Close did not join at deterministic dequeue/start boundary")
	}
	select {
	case err := <-boundaryError:
		t.Fatal(err)
	default:
	}
	select {
	case result := <-job.reply:
		if !errors.Is(result.err, ErrClosed) {
			t.Fatal("dequeued request was not released as closed", result.err)
		}
	default:
		t.Fatal("Close returned without resolving dequeued request")
	}
	if starts.Load() != 0 || killed.Load() != 0 || waited.Load() != 0 {
		t.Fatalf("closed client started a queued replacement worker: starts=%d killed=%d waited=%d", starts.Load(), killed.Load(), waited.Load())
	}
	if len(client.jobs) != 0 {
		t.Fatal("closed client retained queued request bodies")
	}
	if _, err := client.Parse(context.Background(), Generic, "SELECT 2"); !errors.Is(err, ErrClosed) {
		t.Fatal("closed client accepted another request", err)
	}
}
