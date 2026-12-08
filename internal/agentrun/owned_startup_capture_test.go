package agentrun

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/sessionmanager"
	"otto/internal/workspaces"
)

func TestOwnedWorkerReportsAttemptOnlyAtActualStartupBranch(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	hook := sessionmanager.PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *sessionmanager.SpawnContext) (sessionmanager.Injection, error) {
		close(entered)
		<-release
		panic("private ownership hook stops before PTY")
	})
	f := newManagedFixture(t, hook)
	var attempts, captures atomic.Int32
	request := f.request("startup accounting")
	request.OnStartupAttempt = func() { attempts.Add(1) }
	request.OnRetirement = func(*sessionmanager.SessionRetirement) { captures.Add(1) }
	canceled, stopCanceled := context.WithCancel(context.Background())
	stopCanceled()
	if _, err := f.service.RunOwnedChatTurn(canceled, f.ws, f.user, request); err == nil {
		t.Fatal("pre-admission cancellation succeeded")
	}
	if attempts.Load() != 0 || captures.Load() != 0 {
		t.Fatal("pre-start cancellation was called a startup")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := f.service.RunOwnedChatTurn(ctx, f.ws, f.user, request); done <- err }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("private startup did not enter")
	}
	if attempts.Load() != 1 || captures.Load() != 0 {
		t.Fatal("attempt/capture accounting", attempts.Load(), captures.Load())
	}
	cancel()
	unblock()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("canceled startup succeeded")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("original hook did not join")
	}
	if attempts.Load() != 1 || captures.Load() != 0 {
		t.Fatal("failed startup falsely acquired process proof")
	}
}

// Actual private helper only. Re-entering Capture takes the same lifecycle
// lock, so this detects any public callback incorrectly invoked under it.
func TestOwnedRetirementCallbackRunsAfterOriginalLifecycleUnlock(t *testing.T) {
	f := newManagedFixture(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	request := f.request("callback ownership")
	var callbackErr error
	called := false
	request.OnRetirement = func(original *sessionmanager.SessionRetirement) {
		called = true
		reentered, err := f.manager.CaptureSessionRetirement(ctx, original.SessionID())
		callbackErr = err
		if err == nil && !original.SameProcess(reentered) {
			t.Error("callback observed a different process")
		}
		cancel()
	}
	_, err := f.service.RunOwnedChatTurn(ctx, f.ws, f.user, request)
	if !called || callbackErr != nil || err == nil {
		t.Fatal("callback or canceled owner", called, callbackErr, err)
	}
}
