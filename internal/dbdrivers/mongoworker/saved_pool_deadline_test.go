package mongoworker

import (
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"
)

func TestSavedPoolCloseDeadlineWhileAnotherScopeOwnsControl(t *testing.T) {
	held, release := make(chan struct{}), make(chan struct{})
	followerFrames := make(chan wireRequest, 1)
	proc, _ := startFakeMongoWorker(func(req wireRequest) wireResponse {
		if req.Operation == "pool_close" && req.PoolID == 1 {
			close(held)
			<-release
		} else {
			followerFrames <- req
		}
		return wireResponse{Output: json.RawMessage("true")}
	})
	sess := newWorkerSession(proc)
	driver := &Driver{}
	poolA, poolB := &savedReadPool{session: sess}, &savedReadPool{session: sess}
	poolA.id.Store(1)
	poolB.id.Store(2)
	poolA.retired.Store(true)
	poolB.retired.Store(true)
	ctxA, cancelA := context.WithTimeout(context.Background(), 2*time.Second)
	doneA, doneB := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(doneA)
		driver.closeSavedPool(ctxA, capturedSavedPool{pool: poolA})
	}()
	var followerStarted bool
	t.Cleanup(func() {
		close(release)
		<-doneA
		if followerStarted {
			<-doneB
		}
		cancelA()
		_ = sess.stop()
	})
	select {
	case <-held:
	case <-ctxA.Done():
		t.Fatal("first scope did not reach the worker")
	}
	ctxB, cancelB := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancelB()
	followerStarted = true
	go func() {
		defer close(doneB)
		driver.closeSavedPool(ctxB, capturedSavedPool{pool: poolB})
	}()
	select {
	case <-doneB:
		if ctxB.Err() != context.DeadlineExceeded {
			t.Fatalf("follower did not wait under its own deadline: %v", ctxB.Err())
		}
	case <-time.After(300 * time.Millisecond):
		t.Fatal("follower close remained blocked beyond its deadline")
	}
	select {
	case <-doneA:
		t.Fatal("sibling close stopped the first scope's pending control")
	case req := <-followerFrames:
		t.Fatalf("timed-out scope sent unexpected %s frame", req.Operation)
	default:
	}
}

type blockedPoolWriter struct {
	entered, release, finished chan struct{}
}

func (w *blockedPoolWriter) Write([]byte) (int, error) {
	close(w.entered)
	<-w.release
	close(w.finished)
	return 0, io.ErrClosedPipe
}

func (w *blockedPoolWriter) Close() error { return nil }

type blockedPoolProcess struct {
	pipeProcess
	writer *blockedPoolWriter
}

func (p *blockedPoolProcess) Stdin() io.WriteCloser { return p.writer }

func TestSavedPoolCloseDeadlineWhileWorkerWriteIsBlocked(t *testing.T) {
	writer := &blockedPoolWriter{entered: make(chan struct{}), release: make(chan struct{}), finished: make(chan struct{})}
	outR, outW := io.Pipe()
	proc := &blockedPoolProcess{pipeProcess: pipeProcess{stdoutR: outR, done: make(chan struct{})}, writer: writer}
	sess := newWorkerSession(proc)
	pool := &savedReadPool{session: sess}
	pool.id.Store(1)
	pool.retired.Store(true)
	driver := &Driver{}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		driver.closeSavedPool(ctx, capturedSavedPool{pool: pool})
	}()
	t.Cleanup(func() {
		close(writer.release)
		<-returned
		_ = outW.Close()
		close(proc.done)
		_ = sess.stop()
	})
	select {
	case <-writer.entered:
	case <-ctx.Done():
		t.Fatal("close never reached the blocked writer")
	}
	select {
	case <-returned:
		if ctx.Err() != context.DeadlineExceeded {
			t.Fatalf("close returned before its own deadline: %v", ctx.Err())
		}
	case <-time.After(300 * time.Millisecond):
		t.Fatal("blocked stdin held the close observer beyond its deadline")
	}
	select {
	case <-writer.finished:
		t.Fatal("fixture did not keep its underlying write blocked")
	default:
	}
}
